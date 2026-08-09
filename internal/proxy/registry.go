package proxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"go.uber.org/zap"
)

var (
	errNoServicesAvailable = errors.New("no matching upstream service found")
	errNoPortFound         = errors.New("no valid HTTP port found for service")
	errNoTargetSpecified   = errors.New("no target specified")
	ErrNoServicesAvailable = errNoServicesAvailable
	ErrNoPortFound         = errNoPortFound
	ErrNoTargetSpecified   = errNoTargetSpecified
)

type routeSnapshot struct {
	routesByEnvironment        map[string]map[environment.ServiceKind][]environment.Service
	consoleRoutesByEnvironment map[string]map[environment.ServiceKind][]environment.Service
	adminUIByEnvironment       map[string][]environment.AdminUI
	lastRefresh                time.Time
	lastRouteGeneration        time.Time
}

func configuredLogger(logger *zap.Logger) *zap.Logger {
	if logger == nil {
		return zap.NewNop()
	}
	return logger
}

func copyService(service environment.Service) environment.Service {
	out := service
	if out.Labels != nil {
		out.Labels = copyStringMap(out.Labels)
	}
	if out.Annotations != nil {
		out.Annotations = copyStringMap(out.Annotations)
	}
	ports := out.Ports
	if len(ports) > 0 {
		out.Ports = append([]environment.ServicePort(nil), ports...)
	}
	return out
}

func copyServices(services []environment.Service) []environment.Service {
	out := make([]environment.Service, 0, len(services))
	for _, service := range services {
		out = append(out, copyService(service))
	}
	return out
}

func copyAdminUI(adminUI environment.AdminUI) environment.AdminUI {
	out := adminUI
	if out.Labels != nil {
		out.Labels = copyStringMap(out.Labels)
	}
	if out.Annotations != nil {
		out.Annotations = copyStringMap(out.Annotations)
	}
	return out
}

func copyAdminUIs(adminUIs []environment.AdminUI) []environment.AdminUI {
	out := make([]environment.AdminUI, 0, len(adminUIs))
	for _, adminUI := range adminUIs {
		out = append(out, copyAdminUI(adminUI))
	}
	return out
}

func copyStringMap(values map[string]string) map[string]string {
	out := make(map[string]string, len(values))
	for key, value := range values {
		out[key] = value
	}
	return out
}

type Upstream struct {
	URL         *url.URL
	Environment string
	ServiceName string
	ServiceKind environment.ServiceKind
	Port        int32
	Path        string
	Target      string
}

type Registry interface {
	Resolve(environmentName, target string, requestedPort int32) (Upstream, error)
}

type UpstreamRegistryConfig struct {
	Scheme           string
	RefreshInterval  time.Duration
	ListServices     func(string) []environment.Service
	ListEnvironments func() []environment.Environment
	ListAllServices  func() []environment.Service
	ListAdminUI      func(string) []environment.AdminUI
	ListAllAdminUI   func() []environment.AdminUI
	Logger           *zap.Logger
}

type DiscoveryRegistry struct {
	startMu          sync.Mutex
	started          bool
	rebuildMu        sync.Mutex
	listServices     func(string) []environment.Service
	listEnvironments func() []environment.Environment
	listAllServices  func() []environment.Service
	listAdminUI      func(string) []environment.AdminUI
	listAllAdminUI   func() []environment.AdminUI
	scheme           string
	refreshInterval  time.Duration
	logger           *zap.Logger
	snapshot         atomic.Pointer[routeSnapshot]
}

func NewDiscoveryRegistry(listServices func(string) []environment.Service, cfg UpstreamRegistryConfig) *DiscoveryRegistry {
	s := cfg.Scheme
	if s == "" {
		s = "http"
	}

	refreshInterval := cfg.RefreshInterval
	if refreshInterval <= 0 {
		refreshInterval = 5 * time.Second
	}

	return &DiscoveryRegistry{
		listServices:     listServices,
		listEnvironments: cfg.ListEnvironments,
		listAllServices:  cfg.ListAllServices,
		listAdminUI:      cfg.ListAdminUI,
		listAllAdminUI:   cfg.ListAllAdminUI,
		scheme:           s,
		refreshInterval:  refreshInterval,
		logger:           configuredLogger(cfg.Logger),
	}
}

func (d *DiscoveryRegistry) Start(ctx context.Context, interval time.Duration) error {
	if d == nil {
		return errNoServicesAvailable
	}

	d.startMu.Lock()
	defer d.startMu.Unlock()
	if d.started {
		return nil
	}

	if interval <= 0 {
		interval = d.refreshInterval
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	d.refreshInterval = interval

	snapshot, err := d.buildSnapshot()
	if err != nil {
		return err
	}
	d.snapshot.Store(snapshot)
	d.started = true

	if d.refreshInterval <= 0 {
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}

	go func() {
		ticker := time.NewTicker(d.refreshInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				newSnapshot, buildErr := d.buildSnapshot()
				if buildErr != nil {
					d.logger.Warn("proxy registry refresh failed", zap.Error(buildErr))
					continue
				}
				d.snapshot.Store(newSnapshot)
			}
		}
	}()

	return nil
}

func (d *DiscoveryRegistry) resolveSnapshot() *routeSnapshot {
	snapshot := d.snapshot.Load()
	if snapshot != nil {
		return snapshot
	}

	d.rebuildMu.Lock()
	defer d.rebuildMu.Unlock()

	snapshot = d.snapshot.Load()
	if snapshot != nil {
		return snapshot
	}

	newSnapshot, err := d.buildSnapshot()
	if err != nil {
		d.logger.Warn("proxy registry lazy build failed", zap.Error(err))
		return nil
	}
	d.snapshot.Store(newSnapshot)
	return newSnapshot
}

func (d *DiscoveryRegistry) Resolve(environmentName, target string, requestedPort int32) (Upstream, error) {
	target = strings.TrimSpace(strings.ToLower(target))
	if target == "" {
		metrics.RecordProxyCacheMiss()
		return Upstream{}, errNoTargetSpecified
	}
	if d == nil {
		metrics.RecordProxyCacheMiss()
		return Upstream{}, errNoServicesAvailable
	}

	snapshot := d.resolveSnapshot()
	if snapshot == nil {
		metrics.RecordProxyCacheMiss()
		return Upstream{}, errNoServicesAvailable
	}

	if isAdminUITarget(target) {
		adminUIs := d.listAdminUIFromSnapshot(snapshot, environmentName)
		if len(adminUIs) == 0 && d.listAdminUI != nil {
			adminUIs = d.listAdminUI(environmentName)
		}
		if len(adminUIs) == 0 {
			metrics.RecordProxyCacheMiss()
			return Upstream{}, errNoServicesAvailable
		}

		sort.Slice(adminUIs, func(i, j int) bool {
			return adminUIs[i].Name < adminUIs[j].Name
		})

		for _, adminUI := range adminUIs {
			port := adminUI.Port
			if requestedPort > 0 && requestedPort != port {
				continue
			}

			host := adminUIServiceHost(adminUI)
			if host == "" {
				continue
			}

			targetURL, err := buildUpstreamURL(d.scheme, host, port)
			if err != nil {
				continue
			}

			metrics.RecordProxyCacheHit()
			return Upstream{
				URL:         targetURL,
				Environment: environmentName,
				ServiceName: adminUI.ServiceName,
				ServiceKind: environment.ServiceKindAdminUI,
				Port:        port,
				Path:        normalizeAdminUIPath(adminUI.Path),
				Target:      "admin",
			}, nil
		}

		metrics.RecordProxyCacheMiss()
		return Upstream{}, errNoPortFound
	}

	services := d.listFromSnapshot(snapshot, environmentName)
	candidates := filterServices(services, target)
	if len(candidates) == 0 && d.listServices != nil {
		services = d.listServices(environmentName)
		candidates = filterServices(services, target)
	}
	if len(candidates) == 0 {
		metrics.RecordProxyCacheMiss()
		return Upstream{}, errNoServicesAvailable
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].Name < candidates[j].Name
	})

	for _, service := range candidates {
		port, ok := selectHTTPProxyRoutePort(service, requestedPort)
		if !ok {
			continue
		}

		host := upstreamServiceHost(service)
		if host == "" {
			continue
		}

		targetURL, err := buildUpstreamURL(schemeForServiceProxyPort(d.scheme, service, port), host, port)
		if err != nil {
			continue
		}

		targetName := fmt.Sprintf("%s.%s", environmentLabelValue(service.Kind), environmentName)
		metrics.RecordProxyCacheHit()
		return Upstream{
			URL:         targetURL,
			Environment: environmentName,
			ServiceName: service.Name,
			ServiceKind: service.Kind,
			Port:        port,
			Target:      targetName,
		}, nil
	}

	metrics.RecordProxyCacheMiss()
	return Upstream{}, errNoPortFound
}

func (d *DiscoveryRegistry) buildSnapshot() (*routeSnapshot, error) {
	if d == nil {
		return nil, errNoServicesAvailable
	}

	start := time.Now()
	services := d.loadServicesSnapshot()
	adminUISnapshot := d.loadAdminUISnapshot()
	oldSnapshot := d.snapshot.Load()
	oldRoutes := map[string]map[environment.ServiceKind][]environment.Service{}
	if oldSnapshot != nil {
		oldRoutes = snapshotListRoutes(oldSnapshot)
	}

	routesByEnvironment := make(map[string]map[environment.ServiceKind][]environment.Service, len(services))
	for _, service := range services {
		if service.Environment == "" {
			d.logger.Info("route generation skipped", zap.String("reason", "missing_environment"), zap.String("namespace", service.Namespace), zap.String("service", service.Name), zap.String("kind", string(service.Kind)))
			continue
		}
		if !isHTTPProxyRouteService(service) {
			d.logger.Info("route generation skipped",
				zap.String("reason", routeSkipReason(service)),
				zap.String("namespace", service.Namespace),
				zap.String("service", service.Name),
				zap.String("environment", service.Environment),
				zap.String("kind", string(service.Kind)),
			)
			continue
		}
		if upstreamServiceHost(service) == "" {
			d.logger.Info("route generation skipped",
				zap.String("reason", "missing_upstream_host"),
				zap.String("namespace", service.Namespace),
				zap.String("service", service.Name),
				zap.String("environment", service.Environment),
				zap.String("kind", string(service.Kind)),
			)
			continue
		}
		routeService, ok := serviceWithHTTPProxyRoutePort(service)
		if !ok {
			d.logger.Info("route generation skipped",
				zap.String("reason", "unsupported_port"),
				zap.String("namespace", service.Namespace),
				zap.String("service", service.Name),
				zap.String("environment", service.Environment),
				zap.String("kind", string(service.Kind)),
			)
			continue
		}
		if _, ok := routesByEnvironment[service.Environment]; !ok {
			routesByEnvironment[service.Environment] = map[environment.ServiceKind][]environment.Service{}
		}
		routesByEnvironment[service.Environment][service.Kind] = append(routesByEnvironment[service.Environment][service.Kind], routeService)
	}

	for _, kindMap := range routesByEnvironment {
		for kind := range kindMap {
			sort.Slice(kindMap[kind], func(i, j int) bool {
				return kindMap[kind][i].Name < kindMap[kind][j].Name
			})
		}
	}

	consoleRoutesByEnvironment := buildConsoleRoutesByEnvironment(services, routesByEnvironment)

	adminUIByEnvironment := d.buildAdminUIByEnvironment(adminUISnapshot)

	for _, adminUIs := range adminUIByEnvironment {
		sort.Slice(adminUIs, func(i, j int) bool {
			return adminUIs[i].Name < adminUIs[j].Name
		})
	}

	visibleRoutesByEnvironment := mergeRouteMaps(routesByEnvironment, consoleRoutesByEnvironment)
	d.logRouteChanges(oldRoutes, visibleRoutesByEnvironment)

	refreshAt := time.Now()
	lastRouteGeneration := time.Time{}
	activeRouteCount := countRoutesByEnvironment(visibleRoutesByEnvironment)
	if activeRouteCount > 0 {
		lastRouteGeneration = refreshAt
	}

	metrics.RecordProxyCacheRebuildDuration(refreshAt.Sub(start))
	metrics.SetProxyCacheActiveRoutes(activeRouteCount)
	metrics.SetProxyCacheLastRebuildTimestamp(refreshAt)
	return &routeSnapshot{
		routesByEnvironment:        routesByEnvironment,
		consoleRoutesByEnvironment: consoleRoutesByEnvironment,
		adminUIByEnvironment:       adminUIByEnvironment,
		lastRefresh:                refreshAt,
		lastRouteGeneration:        lastRouteGeneration,
	}, nil
}

func buildConsoleRoutesByEnvironment(services []environment.Service, actualRoutes map[string]map[environment.ServiceKind][]environment.Service) map[string]map[environment.ServiceKind][]environment.Service {
	routes := make(map[string]map[environment.ServiceKind][]environment.Service)
	for _, service := range services {
		if !isDiscoveredConsoleRouteService(service) {
			continue
		}
		if len(actualRoutes[service.Environment][service.Kind]) > 0 {
			continue
		}
		if _, ok := routes[service.Environment]; !ok {
			routes[service.Environment] = map[environment.ServiceKind][]environment.Service{}
		}
		routes[service.Environment][service.Kind] = append(routes[service.Environment][service.Kind], service)
	}
	for _, kindMap := range routes {
		for kind := range kindMap {
			sort.Slice(kindMap[kind], func(i, j int) bool {
				return kindMap[kind][i].Name < kindMap[kind][j].Name
			})
		}
	}
	return routes
}

func isDiscoveredConsoleRouteService(service environment.Service) bool {
	if service.Environment == "" || !isRoutableService(service) {
		return false
	}
	switch service.Kind {
	case environment.ServiceKindMySQL, environment.ServiceKindMongoDB, environment.ServiceKindRedis, environment.ServiceKindPostgres:
		return firstTCPServicePort(service) > 0
	default:
		return false
	}
}

func (d *DiscoveryRegistry) loadServicesSnapshot() []environment.Service {
	if d == nil {
		return nil
	}

	var services []environment.Service
	if d.listAllServices != nil {
		services = append(services, d.listAllServices()...)
	}

	if len(services) == 0 && d.listEnvironments != nil && d.listServices != nil {
		for _, environment := range d.listEnvironments() {
			services = append(services, d.listServices(environment.Name)...)
		}
	}

	if len(services) > 0 {
		return services
	}

	return nil
}

func (d *DiscoveryRegistry) loadAdminUISnapshot() []environment.AdminUI {
	if d == nil {
		return nil
	}

	if d.listAllAdminUI != nil {
		return d.listAllAdminUI()
	}

	if d.listAdminUI == nil || d.listEnvironments == nil {
		return nil
	}

	all := make([]environment.AdminUI, 0)
	for _, environment := range d.listEnvironments() {
		all = append(all, d.listAdminUI(environment.Name)...)
	}

	if len(all) > 0 {
		return all
	}

	return nil
}

func (d *DiscoveryRegistry) buildAdminUIByEnvironment(snapshot []environment.AdminUI) map[string][]environment.AdminUI {
	adminUIByEnvironment := make(map[string][]environment.AdminUI, len(snapshot))
	for _, adminUI := range snapshot {
		if adminUI.Environment == "" {
			continue
		}
		adminUIByEnvironment[adminUI.Environment] = append(adminUIByEnvironment[adminUI.Environment], adminUI)
	}
	for _, adminUIs := range adminUIByEnvironment {
		sort.Slice(adminUIs, func(i, j int) bool {
			return adminUIs[i].Name < adminUIs[j].Name
		})
	}
	return adminUIByEnvironment
}

func (d *DiscoveryRegistry) logRouteChanges(oldRoutes, newRoutes map[string]map[environment.ServiceKind][]environment.Service) {
	for envName, byKind := range newRoutes {
		for kind, services := range byKind {
			for _, service := range services {
				if routeContains(oldRoutes, envName, kind, service.Name) {
					continue
				}
				port := routeLogPort(service)
				d.logger.Info("proxy route registered",
					zap.String("namespace", service.Namespace),
					zap.String("service", service.Name),
					zap.String("environment", envName),
					zap.String("tool", string(kind)),
					zap.Int32("port", port),
					zap.String("target", fmt.Sprintf("%s:%d", service.Name, port)),
					zap.String("route", routeForTool(string(kind), envName)),
				)
			}
		}
	}
	d.logRemovedRoutes(oldRoutes, newRoutes)
}

func (d *DiscoveryRegistry) logRemovedRoutes(oldRoutes, newRoutes map[string]map[environment.ServiceKind][]environment.Service) {
	for envName, byKind := range oldRoutes {
		for kind, services := range byKind {
			for _, service := range services {
				if routeContains(newRoutes, envName, kind, service.Name) {
					continue
				}
				d.logger.Info("proxy route removed",
					zap.String("namespace", service.Namespace),
					zap.String("service", service.Name),
					zap.String("environment", envName),
					zap.String("tool", string(kind)),
					zap.String("route", routeForTool(string(kind), envName)),
				)
			}
		}
	}
}

func routeContains(routes map[string]map[environment.ServiceKind][]environment.Service, envName string, kind environment.ServiceKind, serviceName string) bool {
	for _, service := range routes[envName][kind] {
		if service.Name == serviceName {
			return true
		}
	}
	return false
}

func routeLogPort(service environment.Service) int32 {
	if port, ok := selectHTTPProxyRoutePort(service, 0); ok {
		return port
	}
	return firstTCPServicePort(service)
}

func firstTCPServicePort(service environment.Service) int32 {
	for _, port := range service.Ports {
		if isTCPPort(port) {
			return port.Port
		}
	}
	return 0
}

func countRoutesByEnvironment(routes map[string]map[environment.ServiceKind][]environment.Service) int {
	total := 0
	for _, byKind := range routes {
		for _, services := range byKind {
			total += len(services)
		}
	}
	return total
}

func mergeRouteMaps(routeMaps ...map[string]map[environment.ServiceKind][]environment.Service) map[string]map[environment.ServiceKind][]environment.Service {
	out := make(map[string]map[environment.ServiceKind][]environment.Service)
	for _, routes := range routeMaps {
		for envName, byKind := range routes {
			kindMap, ok := out[envName]
			if !ok {
				kindMap = map[environment.ServiceKind][]environment.Service{}
				out[envName] = kindMap
			}
			for kind, services := range byKind {
				kindMap[kind] = append(kindMap[kind], copyServices(services)...)
			}
		}
	}
	for _, byKind := range out {
		for kind := range byKind {
			sort.Slice(byKind[kind], func(i, j int) bool {
				return byKind[kind][i].Name < byKind[kind][j].Name
			})
		}
	}
	return out
}

func snapshotListRoutes(snapshot *routeSnapshot) map[string]map[environment.ServiceKind][]environment.Service {
	if snapshot == nil {
		return map[string]map[environment.ServiceKind][]environment.Service{}
	}
	return mergeRouteMaps(snapshot.routesByEnvironment, snapshot.consoleRoutesByEnvironment)
}

func (d *DiscoveryRegistry) listFromSnapshot(snapshot *routeSnapshot, environmentName string) []environment.Service {
	if snapshot == nil {
		return nil
	}

	byKind := snapshot.routesByEnvironment[environmentName]
	if len(byKind) == 0 {
		return nil
	}

	out := make([]environment.Service, 0)
	for _, services := range byKind {
		out = append(out, services...)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind == out[j].Kind {
			return out[i].Name < out[j].Name
		}
		return out[i].Kind < out[j].Kind
	})
	return copyServices(out)
}

func (d *DiscoveryRegistry) listAdminUIFromSnapshot(snapshot *routeSnapshot, environmentName string) []environment.AdminUI {
	if snapshot == nil {
		return nil
	}

	items, exists := snapshot.adminUIByEnvironment[environmentName]
	if !exists {
		return nil
	}

	out := copyAdminUIs(items)
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (d *DiscoveryRegistry) ListRoutes() map[string]map[string][]environment.Service {
	snapshot := d.resolveSnapshot()
	if snapshot == nil {
		return map[string]map[string][]environment.Service{}
	}

	visibleRoutes := snapshotListRoutes(snapshot)
	out := make(map[string]map[string][]environment.Service, len(visibleRoutes))
	for environmentName, byKind := range visibleRoutes {
		kindMap, ok := out[environmentName]
		if !ok {
			kindMap = map[string][]environment.Service{}
			out[environmentName] = kindMap
		}
		for kind, services := range byKind {
			kindMap[string(kind)] = copyServices(services)
		}
	}
	return out
}

func (d *DiscoveryRegistry) ListAdminUI() map[string][]environment.AdminUI {
	snapshot := d.resolveSnapshot()
	if snapshot == nil {
		return map[string][]environment.AdminUI{}
	}

	out := make(map[string][]environment.AdminUI, len(snapshot.adminUIByEnvironment))
	for envName, adminUIs := range snapshot.adminUIByEnvironment {
		out[envName] = copyAdminUIs(adminUIs)
	}
	return out
}

func (d *DiscoveryRegistry) ListAdminUIByEnvironment(environmentName string) []environment.AdminUI {
	items := d.listAdminUIFromSnapshot(d.resolveSnapshot(), environmentName)
	if len(items) == 0 {
		return []environment.AdminUI{}
	}
	return copyAdminUIs(items)
}

func (d *DiscoveryRegistry) LastRouteUpdateAt() time.Time {
	snapshot := d.resolveSnapshot()
	if snapshot == nil {
		return time.Time{}
	}
	return snapshot.lastRefresh
}

func (d *DiscoveryRegistry) LastSuccessfulRouteGenerationAt() time.Time {
	snapshot := d.resolveSnapshot()
	if snapshot == nil {
		return time.Time{}
	}
	return snapshot.lastRouteGeneration
}

func (d *DiscoveryRegistry) Invalidate() {
	d.snapshot.Store(nil)
}

func filterServices(services []environment.Service, target string) []environment.Service {
	if target == "" {
		return nil
	}

	target = strings.TrimSpace(target)

	var result []environment.Service
	for _, service := range services {
		if !isHTTPProxyRouteService(service) {
			continue
		}
		if strings.EqualFold(service.Name, target) || strings.EqualFold(string(service.Kind), target) {
			result = append(result, service)
		}
	}
	return result
}

func isRoutableService(service environment.Service) bool {
	clusterIP := strings.TrimSpace(service.ClusterIP)
	return clusterIP != "" && !strings.EqualFold(clusterIP, "None")
}

func isHTTPProxyRouteService(service environment.Service) bool {
	if !isRoutableService(service) {
		return false
	}
	_, ok := selectHTTPProxyRoutePort(service, 0)
	return ok
}

func isAdminUITarget(target string) bool {
	if target == "" {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(target), "admin") || strings.EqualFold(strings.TrimSpace(target), "admin-ui")
}

func selectHTTPProxyRoutePort(service environment.Service, preferred int32) (int32, bool) {
	if len(service.Ports) == 0 {
		return 0, false
	}

	if preferred > 0 {
		for _, port := range service.Ports {
			if port.Port == preferred && isAllowedHTTPProxyPort(service, port) {
				return port.Port, true
			}
		}
		return 0, false
	}

	if labelPort := explicitProxyPortValue(service); labelPort != "" {
		for _, port := range service.Ports {
			if strconv.FormatInt(int64(port.Port), 10) == labelPort && isTCPPort(port) {
				return port.Port, true
			}
		}
	}

	for _, candidate := range preferredHTTPProxyPortsForService(service) {
		for _, port := range service.Ports {
			if port.Port == candidate && isTCPPort(port) {
				return port.Port, true
			}
		}
	}

	for _, port := range service.Ports {
		if isAllowedHTTPProxyPort(service, port) {
			return port.Port, true
		}
	}

	return 0, false
}

func serviceWithHTTPProxyRoutePort(service environment.Service) (environment.Service, bool) {
	selectedPort, ok := selectHTTPProxyRoutePort(service, 0)
	if !ok {
		return environment.Service{}, false
	}

	out := copyService(service)
	for _, port := range service.Ports {
		if port.Port == selectedPort && isTCPPort(port) {
			out.Ports = []environment.ServicePort{port}
			return out, true
		}
	}

	out.Ports = []environment.ServicePort{{
		Name:     "http",
		Protocol: "TCP",
		Port:     selectedPort,
	}}
	return out, true
}

func preferredHTTPProxyPortsForService(service environment.Service) []int32 {
	name := normalizedServiceName(service)
	switch service.Kind {
	case environment.ServiceKindMySQL:
		if name == "phpmyadmin" || serviceLabelEquals(service, "app.kubernetes.io/name", "phpmyadmin") {
			return []int32{80, 443}
		}
	case environment.ServiceKindMongoDB:
		if name == "mongo-express" || serviceLabelEquals(service, "app", "mongo-express") || serviceLabelEquals(service, "app.kubernetes.io/name", "mongo-express") {
			return []int32{8081}
		}
	case environment.ServiceKindRabbitMQ:
		if name == "rabbitmq" || serviceLabelEquals(service, "app.kubernetes.io/name", "rabbitmq") {
			return rabbitmqPreferredPorts(service)
		}
	case environment.ServiceKindRedis:
		if isRedisCommanderService(service) {
			return []int32{80, 8081}
		}
	case environment.ServiceKindPostgres:
		if isPgwebService(service) {
			return []int32{80, 8081}
		}
	}

	if isExplicitAdminUIService(service) {
		return []int32{80, 443, 8080, 8081, 8443, 3000}
	}

	return nil
}

func isAllowedHTTPProxyPort(service environment.Service, port environment.ServicePort) bool {
	if !isTCPPort(port) {
		return false
	}

	name := normalizedServiceName(service)
	if service.Kind == environment.ServiceKindRabbitMQ &&
		(name == "rabbitmq" || serviceLabelEquals(service, "app.kubernetes.io/name", "rabbitmq")) {
		return port.Port == 15672 || isRabbitMQManagementPortName(port.Name)
	}
	if isExplicitAdminUIService(service) {
		return true
	}

	switch service.Kind {
	case environment.ServiceKindMySQL:
		return (name == "phpmyadmin" || serviceLabelEquals(service, "app.kubernetes.io/name", "phpmyadmin")) &&
			(port.Port == 80 || port.Port == 443)
	case environment.ServiceKindMongoDB:
		return (name == "mongo-express" || serviceLabelEquals(service, "app", "mongo-express") || serviceLabelEquals(service, "app.kubernetes.io/name", "mongo-express")) &&
			port.Port == 8081
	case environment.ServiceKindRedis:
		return isRedisCommanderService(service) && (port.Port == 80 || port.Port == 8081)
	case environment.ServiceKindPostgres:
		return isPgwebService(service) && (port.Port == 80 || port.Port == 8081)
	default:
		return false
	}
}

func isRedisCommanderService(service environment.Service) bool {
	name := normalizedServiceName(service)
	return strings.HasPrefix(name, "admin-gateway-redis-commander") ||
		serviceLabelEquals(service, "app.kubernetes.io/name", "admin-gateway-redis-commander") ||
		serviceLabelEquals(service, "admin-gateway.io/component", "redis-console")
}

func isPgwebService(service environment.Service) bool {
	name := normalizedServiceName(service)
	return strings.HasPrefix(name, "admin-gateway-pgweb") ||
		serviceLabelEquals(service, "app.kubernetes.io/name", "admin-gateway-pgweb") ||
		serviceLabelEquals(service, "admin-gateway.io/component", "postgresql-console")
}

func routeSkipReason(service environment.Service) string {
	if !isRoutableService(service) {
		return "headless_service"
	}
	if _, ok := selectHTTPProxyRoutePort(service, 0); !ok {
		return "unsupported_port"
	}
	return "missing_admin_ui"
}

func isExplicitAdminUIService(service environment.Service) bool {
	return strings.EqualFold(strings.TrimSpace(service.Labels[environment.AdminUIDiscoveryLabel]), "true")
}

func isTCPPort(port environment.ServicePort) bool {
	return strings.EqualFold(port.Protocol, "TCP")
}

func normalizedServiceName(service environment.Service) string {
	return strings.ToLower(strings.TrimSpace(service.Name))
}

func serviceLabelEquals(service environment.Service, key, value string) bool {
	return strings.EqualFold(strings.TrimSpace(service.Labels[key]), value)
}

func environmentLabelValue(kind environment.ServiceKind) string {
	return string(kind)
}

// isRabbitMQManagementPortName returns true for port names that indicate a RabbitMQ HTTP management port.
// This handles cases where the management port is not 15672 but has a descriptive name.
func isRabbitMQManagementPortName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "management", "http-management", "http-stats", "http", "admin", "web":
		return true
	}
	return strings.Contains(lower, "management") || strings.Contains(lower, "admin-ui")
}

// rabbitmqPreferredPorts returns ports to try for RabbitMQ management UI.
// Standard management port 15672 is first; any port explicitly named for management is appended.
func rabbitmqPreferredPorts(service environment.Service) []int32 {
	ports := []int32{15672}
	for _, p := range service.Ports {
		if p.Port != 15672 && isRabbitMQManagementPortName(p.Name) {
			ports = append(ports, p.Port)
		}
	}
	return ports
}

func upstreamServiceHost(service environment.Service) string {
	if !isRoutableService(service) {
		return ""
	}

	name := strings.TrimSpace(service.Name)
	namespace := strings.TrimSpace(service.Namespace)
	if name != "" && namespace != "" {
		return fmt.Sprintf("%s.%s.svc.cluster.local", name, namespace)
	}

	host := strings.TrimSpace(service.ClusterIP)
	if host == "" {
		return ""
	}
	return host
}

func adminUIServiceHost(adminUI environment.AdminUI) string {
	namespace := strings.TrimSpace(adminUI.Namespace)
	if namespace == "" {
		return ""
	}
	serviceName := strings.TrimSpace(adminUI.ServiceName)
	if serviceName == "" {
		serviceName = strings.TrimSpace(adminUI.Name)
	}
	if serviceName == "" {
		return ""
	}
	return fmt.Sprintf("%s.%s.svc.cluster.local", serviceName, namespace)
}

func normalizeAdminUIPath(raw string) string {
	path := strings.TrimSpace(raw)
	if path == "" {
		return "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return path
}

func schemeForProxyPort(defaultScheme string, port int32) string {
	if port == 443 || port == 8443 {
		return "https"
	}
	if defaultScheme == "" {
		return "http"
	}
	return defaultScheme
}

func schemeForServiceProxyPort(defaultScheme string, service environment.Service, port int32) string {
	if explicit := strings.ToLower(strings.TrimSpace(service.Annotations[environment.ServiceProxySchemeAnnotation])); explicit == "http" || explicit == "https" {
		return explicit
	}
	return schemeForProxyPort(defaultScheme, port)
}

func explicitProxyPortValue(service environment.Service) string {
	if value := strings.TrimSpace(service.Annotations[environment.ServiceProxyPortAnnotation]); value != "" {
		return value
	}
	return strings.TrimSpace(service.Labels[environment.AdminUIPortLabel])
}

func routeForTool(tool, environmentName string) string {
	if tool == string(environment.ServiceKindRabbitMQ) {
		return "/rabbitmq/" + environmentName
	}
	return "/proxy/" + tool + "/" + environmentName
}

func buildUpstreamURL(scheme, host string, port int32) (*url.URL, error) {
	var hostPort string
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") && !strings.HasSuffix(host, "]") {
		hostPort = net.JoinHostPort(host, fmt.Sprintf("%d", port))
	} else {
		hostPort = fmt.Sprintf("%s:%d", host, port)
	}
	return url.Parse(fmt.Sprintf("%s://%s", scheme, hostPort))
}
