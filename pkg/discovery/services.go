package discovery

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

type ServiceDiscovery struct {
	client            kubernetes.Interface
	serviceInformer   cache.SharedIndexInformer
	runMu             sync.Mutex
	runCancel         context.CancelFunc
	mu                sync.RWMutex
	servicesByEnv     map[string]map[string]environment.Service
	rawServices       map[string]serviceDiagnosticObservation
	environmentLookup func(string) bool
	synced            bool
	lastSyncAt        time.Time
	syncDuration      time.Duration
	lastEventAt       time.Time
	watchdog          WatchdogOptions
	watchdogRestarts  int
	watchdogRestartAt time.Time
	watchdogReason    string
	SyncTimeout       time.Duration
	logger            *zap.Logger
}

type serviceDiagnosticObservation struct {
	Namespace          string
	Name               string
	ClusterIP          string
	InEnvironment      bool
	Headless           bool
	Classified         bool
	Kind               environment.ServiceKind
	Tool               string
	Port               int32
	AdminUICandidate   bool
	IgnoreReason       string
	ClassifierWarnings []string
}

type ServiceListOptions struct {
	SyncTimeout       time.Duration
	EnvironmentLookup func(string) bool
	Logger            *zap.Logger
	Watchdog          WatchdogOptions
}

func NewServiceDiscovery(client kubernetes.Interface, opts ServiceListOptions) *ServiceDiscovery {
	syncTimeout := DefaultCacheSyncTimeout
	if opts.SyncTimeout > 0 {
		syncTimeout = opts.SyncTimeout
	}

	return &ServiceDiscovery{
		client:            client,
		servicesByEnv:     map[string]map[string]environment.Service{},
		rawServices:       map[string]serviceDiagnosticObservation{},
		environmentLookup: opts.EnvironmentLookup,
		watchdog:          normalizeWatchdogOptions(opts.Watchdog),
		SyncTimeout:       syncTimeout,
		logger:            configuredLogger(opts.Logger),
	}
}

func (d *ServiceDiscovery) Start(ctx context.Context) error {
	if err := d.restartInformer(ctx, "initial_start"); err != nil {
		return err
	}
	startInformerWatchdog(ctx, "services", d.watchdog, d.logger, d.lastInformerEventAt, d.watchdogRestartCount, d.restartInformer)
	return nil
}

func (d *ServiceDiscovery) restartInformer(ctx context.Context, reason string) error {
	d.runMu.Lock()
	defer d.runMu.Unlock()

	logger := d.logger
	startedAt := time.Now()
	logger.Info("service informer started", zap.Duration("sync_timeout", d.SyncTimeout), zap.String("reason", reason))

	if d.runCancel != nil {
		d.runCancel()
		d.runCancel = nil
	}

	informer := d.newServiceInformer()
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    d.handleAdd,
		UpdateFunc: d.handleUpdate,
		DeleteFunc: d.handleDelete,
	})

	runCtx, cancel := context.WithCancel(ctx)
	d.runCancel = cancel
	d.serviceInformer = informer

	go informer.Run(runCtx.Done())

	select {
	case ok := <-waitForCacheSync(runCtx.Done(), informer.HasSynced):
		if !ok {
			logger.Warn("service informer sync failed")
			cancel()
			return fmt.Errorf("service informer failed to sync")
		}
		d.markSynced(startedAt)
		d.markWatchdogRestart(reason)
		logger.Info("service informer synced", zap.Duration("sync_duration", time.Since(startedAt)), zap.String("reason", reason))
		return nil
	case <-time.After(d.SyncTimeout):
		logger.Warn("service discovery timed out waiting for cache sync", zap.Duration("timeout", d.SyncTimeout))
		cancel()
		return fmt.Errorf("service informer sync timeout after %s", d.SyncTimeout)
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (d *ServiceDiscovery) newServiceInformer() cache.SharedIndexInformer {
	factory := informers.NewSharedInformerFactoryWithOptions(
		d.client,
		DefaultInformerResyncPeriod,
		informers.WithTweakListOptions(func(opts *metav1.ListOptions) {
			applyInformerWatchTimeout(opts)
		}),
	)
	return factory.Core().V1().Services().Informer()
}

func (d *ServiceDiscovery) ListByEnvironment(environmentName string) []environment.Service {
	if environmentName == "" {
		return []environment.Service{}
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	servicesByName, exists := d.servicesByEnv[environmentName]
	if !exists {
		return []environment.Service{}
	}

	out := make([]environment.Service, 0, len(servicesByName))
	for _, svc := range servicesByName {
		item := svc
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})

	return out
}

func (d *ServiceDiscovery) ListEnvironments() []environment.Environment {
	d.mu.RLock()
	defer d.mu.RUnlock()

	out := make([]environment.Environment, 0, len(d.servicesByEnv))
	for env := range d.servicesByEnv {
		out = append(out, environment.Environment{Name: env})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (d *ServiceDiscovery) CountByKind(kind environment.ServiceKind) int {
	d.mu.RLock()
	defer d.mu.RUnlock()

	total := 0
	for _, servicesByName := range d.servicesByEnv {
		for _, service := range servicesByName {
			if service.Kind == kind {
				total++
			}
		}
	}
	return total
}

func (d *ServiceDiscovery) Count() int {
	d.mu.RLock()
	defer d.mu.RUnlock()

	total := 0
	for _, servicesByName := range d.servicesByEnv {
		total += len(servicesByName)
	}
	return total
}

func (d *ServiceDiscovery) Diagnostics() InformerDiagnostics {
	d.mu.RLock()
	defer d.mu.RUnlock()

	return informerDiagnosticsSnapshot(
		d.synced,
		d.lastSyncAt,
		d.syncDuration,
		d.lastEventAt,
		d.watchdog,
		d.watchdogRestarts,
		d.watchdogRestartAt,
		d.watchdogReason,
	)
}

func (d *ServiceDiscovery) ServiceDiagnostics() ServiceDiagnostics {
	d.mu.RLock()
	defer d.mu.RUnlock()

	kinds := map[string]int{
		string(environment.ServiceKindMySQL):    0,
		string(environment.ServiceKindMongoDB):  0,
		string(environment.ServiceKindRabbitMQ): 0,
		string(environment.ServiceKindRedis):    0,
		string(environment.ServiceKindPostgres): 0,
		string(environment.ServiceKindMemcache): 0,
	}
	watchedNamespaces := map[string]struct{}{}
	environmentNamespaces := map[string]struct{}{}
	rawWatched := 0
	inEnvironment := 0
	headless := 0
	nonEnvironment := 0
	classified := 0
	adminUICandidates := 0
	var warnings []string

	for _, observed := range d.rawServices {
		rawWatched++
		if observed.Namespace != "" {
			watchedNamespaces[observed.Namespace] = struct{}{}
		}
		if observed.InEnvironment {
			inEnvironment++
			environmentNamespaces[observed.Namespace] = struct{}{}
		} else {
			nonEnvironment++
		}
		if observed.Headless {
			headless++
		}
		if observed.Classified {
			classified++
			kinds[string(observed.Kind)]++
		}
		if observed.AdminUICandidate {
			adminUICandidates++
		}
		warnings = append(warnings, observed.ClassifierWarnings...)
	}

	totalWarnings := len(warnings)
	// Keep only the most recent 10 entries for the API response payload; the
	// total count is preserved separately so the UI can show "X of N".
	if len(warnings) > 10 {
		warnings = warnings[len(warnings)-10:]
	}

	return ServiceDiagnostics{
		InformerDiagnostics: informerDiagnosticsSnapshot(
			d.synced,
			d.lastSyncAt,
			d.syncDuration,
			d.lastEventAt,
			d.watchdog,
			d.watchdogRestarts,
			d.watchdogRestartAt,
			d.watchdogReason,
		),
		WatchedNamespaces:               len(watchedNamespaces),
		EnvironmentNamespaces:           len(environmentNamespaces),
		RawWatchedServices:              rawWatched,
		ServicesInEnvironmentNamespaces: inEnvironment,
		IgnoredHeadlessServices:         headless,
		IgnoredNonEnvironmentServices:   nonEnvironment,
		ClassifiedServices:              classified,
		ClassifiedServiceKinds:          kinds,
		AdminUICandidates:               adminUICandidates,
		TotalClassifierWarnings:         totalWarnings,
		LastClassifierWarnings:          warnings,
	}
}

func (d *ServiceDiscovery) lastInformerEventAt() time.Time {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lastEventAt
}

func (d *ServiceDiscovery) watchdogRestartCount() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.watchdogRestarts
}

func (d *ServiceDiscovery) CountTotalByKind() map[string]int {
	d.mu.RLock()
	defer d.mu.RUnlock()

	counts := map[string]int{
		string(environment.ServiceKindMySQL):    0,
		string(environment.ServiceKindMongoDB):  0,
		string(environment.ServiceKindRabbitMQ): 0,
		string(environment.ServiceKindRedis):    0,
		string(environment.ServiceKindPostgres): 0,
		string(environment.ServiceKindMemcache): 0,
	}
	for _, servicesByName := range d.servicesByEnv {
		for _, service := range servicesByName {
			counts[string(service.Kind)]++
		}
	}
	return counts
}

func (d *ServiceDiscovery) handleAdd(obj interface{}) {
	svc, ok := convertService(obj)
	if !ok || svc == nil {
		d.logger.Warn("failed to parse added service event")
		return
	}
	observed := d.observe(svc)
	d.logServiceEvent("add", svc, observed)
	discovered, ok := serviceFromObject(svc, d.environmentLookup)
	if !ok {
		d.logServiceIgnored(svc, observed)
		return
	}
	d.logServiceClassified("add", discovered, observed)
	d.set(discovered)
}

func (d *ServiceDiscovery) handleUpdate(_, newObj interface{}) {
	svc, ok := convertService(newObj)
	if !ok || svc == nil {
		d.logger.Warn("failed to parse updated service event")
		return
	}
	observed := d.observe(svc)
	d.logServiceEvent("update", svc, observed)
	discovered, ok := serviceFromObject(svc, d.environmentLookup)
	if !ok {
		d.logServiceIgnored(svc, observed)
		d.deleteFromNamespace(svc.Namespace, svc.Name)
		return
	}
	d.logServiceClassified("update", discovered, observed)
	d.set(discovered)
}

func (d *ServiceDiscovery) handleDelete(obj interface{}) {
	svc, ok := convertService(obj)
	if ok && svc != nil {
		d.logger.Info("service delete received", zap.String("namespace", svc.Namespace), zap.String("service", svc.Name))
		d.deleteRaw(svc.Namespace, svc.Name)
		d.deleteFromNamespace(svc.Namespace, svc.Name)
		return
	}

	tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
	if !ok || tombstone.Obj == nil {
		return
	}

	if svc, ok := tombstone.Obj.(*corev1.Service); ok && svc != nil {
		d.logger.Info("service delete received", zap.String("namespace", svc.Namespace), zap.String("service", svc.Name), zap.Bool("tombstone", true))
		d.deleteRaw(svc.Namespace, svc.Name)
		d.deleteFromNamespace(svc.Namespace, svc.Name)
	}
}

func (d *ServiceDiscovery) observe(svc *corev1.Service) serviceDiagnosticObservation {
	observed := serviceObservation(svc, d.environmentLookup)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.rawServices[svc.Namespace+"/"+svc.Name] = observed
	d.lastEventAt = time.Now().UTC()
	return observed
}

func (d *ServiceDiscovery) logServiceEvent(action string, svc *corev1.Service, observed serviceDiagnosticObservation) {
	d.logger.Info("service event received",
		zap.String("event", action),
		zap.String("namespace", svc.Namespace),
		zap.String("service", svc.Name),
		zap.String("cluster_ip", svc.Spec.ClusterIP),
		zap.Int("ports", len(svc.Spec.Ports)),
		zap.Bool("environment_namespace", observed.InEnvironment),
		zap.Bool("headless", observed.Headless),
	)
}

func (d *ServiceDiscovery) logServiceIgnored(svc *corev1.Service, observed serviceDiagnosticObservation) {
	reason := observed.IgnoreReason
	if reason == "" {
		reason = "no_classifier_match"
	}
	fields := []zap.Field{
		zap.String("namespace", svc.Namespace),
		zap.String("service", svc.Name),
		zap.String("reason", reason),
	}
	if len(observed.ClassifierWarnings) > 0 {
		fields = append(fields, zap.Strings("warnings", observed.ClassifierWarnings))
		d.logger.Debug("classifier warning", fields...)
		return
	}
	d.logger.Info("service ignored", fields...)
}

func (d *ServiceDiscovery) logServiceClassified(action string, service environment.Service, observed serviceDiagnosticObservation) {
	fields := []zap.Field{
		zap.String("event", action),
		zap.String("namespace", service.Namespace),
		zap.String("service", service.Name),
		zap.String("environment", service.Environment),
		zap.String("kind", string(service.Kind)),
		zap.String("tool", observed.Tool),
		zap.Int32("port", observed.Port),
	}
	if observed.AdminUICandidate {
		d.logger.Info("admin UI classified", append(fields, zap.String("route", routeForTool(observed.Tool, service.Environment)))...)
		return
	}
	d.logger.Info("service classified", fields...)
}

func (d *ServiceDiscovery) deleteRaw(namespace, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.rawServices, namespace+"/"+name)
	d.lastEventAt = time.Now().UTC()
}

func (d *ServiceDiscovery) set(service environment.Service) {
	d.mu.Lock()
	defer d.mu.Unlock()

	existing, ok := d.servicesByEnv[service.Environment]
	if !ok {
		existing = map[string]environment.Service{}
		d.servicesByEnv[service.Environment] = existing
	}

	existing[service.Namespace+"/"+service.Name] = service
	d.lastEventAt = time.Now().UTC()
}

func (d *ServiceDiscovery) deleteFromNamespace(namespace, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	envFromName, maybe := environmentFromServiceName(name)
	if maybe {
		d.logger.Debug("deleting managed service from cache", zap.String("environment", envFromName), zap.String("namespace", namespace), zap.String("service", name))
		services, ok := d.servicesByEnv[envFromName]
		if ok {
			delete(services, namespace+"/"+name)
			if len(services) == 0 {
				delete(d.servicesByEnv, envFromName)
			}
			d.lastEventAt = time.Now().UTC()
		}
		return
	}

	for env, services := range d.servicesByEnv {
		delete(services, namespace+"/"+name)
		if len(services) == 0 {
			delete(d.servicesByEnv, env)
		}
	}
	d.lastEventAt = time.Now().UTC()
}

func (d *ServiceDiscovery) markSynced(startedAt time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.synced = true
	d.lastSyncAt = time.Now().UTC()
	d.syncDuration = time.Since(startedAt)
	if d.lastEventAt.IsZero() {
		d.lastEventAt = d.lastSyncAt
	}
}

func (d *ServiceDiscovery) markWatchdogRestart(reason string) {
	if reason == "" || reason == "initial_start" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.watchdogRestarts++
	d.watchdogRestartAt = time.Now().UTC()
	d.watchdogReason = reason
	metrics.RecordInformerWatchdogRestart("service")
}

func serviceFromObject(svc *corev1.Service, environmentLookup func(string) bool) (environment.Service, bool) {
	namespace := strings.TrimSpace(svc.Namespace)
	if namespace == "" {
		return environment.Service{}, false
	}

	if environmentLookup != nil && !environmentLookup(namespace) {
		return environment.Service{}, false
	}
	if isHeadlessService(svc) {
		return environment.Service{}, false
	}

	kind, environmentName, ok := classifyService(svc)
	if !ok {
		return environment.Service{}, false
	}
	if environmentName == "" {
		environmentName = namespace
	}
	if environmentLookup != nil {
		environmentName = namespace
	}

	return environment.Service{
		Name:        svc.Name,
		Kind:        kind,
		Environment: environmentName,
		Namespace:   svc.Namespace,
		ClusterIP:   svc.Spec.ClusterIP,
		Labels:      copyMap(svc.Labels),
		Annotations: copyMap(svc.Annotations),
		Ports:       mapPorts(svc),
	}, true
}

func serviceObservation(svc *corev1.Service, environmentLookup func(string) bool) serviceDiagnosticObservation {
	observed := serviceDiagnosticObservation{
		Namespace: svc.Namespace,
		Name:      svc.Name,
		ClusterIP: svc.Spec.ClusterIP,
		Headless:  isHeadlessService(svc),
	}

	namespace := strings.TrimSpace(svc.Namespace)
	if namespace == "" {
		observed.ClassifierWarnings = append(observed.ClassifierWarnings, fmt.Sprintf("%s/%s ignored: missing namespace", svc.Namespace, svc.Name))
		observed.IgnoreReason = "missing_namespace"
		return observed
	}

	observed.InEnvironment = environmentLookup == nil || environmentLookup(namespace)
	if !observed.InEnvironment {
		observed.IgnoreReason = "namespace_not_environment"
		return observed
	}
	if observed.Headless {
		observed.IgnoreReason = "headless_service"
		return observed
	}

	kind, _, ok := classifyService(svc)
	if !ok {
		if knownApplicationServiceNames[strings.ToLower(strings.TrimSpace(svc.Name))] {
			observed.IgnoreReason = "known_application_service"
			return observed
		}
		observed.ClassifierWarnings = append(observed.ClassifierWarnings, fmt.Sprintf("%s/%s ignored: classifier did not match labels, name, or ports", svc.Namespace, svc.Name))
		observed.IgnoreReason = "no_classifier_match"
		return observed
	}

	observed.Classified = true
	observed.Kind = kind
	observed.Tool = toolForServiceKind(kind)
	observed.Port = firstTCPPort(svc)
	if warning := explicitProxyPortWarning(svc); warning != "" {
		observed.ClassifierWarnings = append(observed.ClassifierWarnings, warning)
	}
	observed.AdminUICandidate = isAdminUIServiceCandidate(svc, kind)
	if observed.AdminUICandidate {
		observed.Port = adminUIPort(svc, kind)
	}
	return observed
}

func firstTCPPort(svc *corev1.Service) int32 {
	for _, svcPort := range svc.Spec.Ports {
		if strings.EqualFold(string(svcPort.Protocol), string(corev1.ProtocolTCP)) {
			return svcPort.Port
		}
	}
	if len(svc.Spec.Ports) > 0 {
		return svc.Spec.Ports[0].Port
	}
	return 0
}

func adminUIPort(svc *corev1.Service, kind environment.ServiceKind) int32 {
	if port, ok := explicitProxyPort(svc); ok && hasServicePort(svc, port) {
		return port
	}

	candidates := []int32{}
	switch kind {
	case environment.ServiceKindMySQL:
		candidates = []int32{80, 443}
	case environment.ServiceKindMongoDB:
		candidates = []int32{8081}
	case environment.ServiceKindRabbitMQ:
		candidates = []int32{15672}
	}
	for _, candidate := range candidates {
		for _, svcPort := range svc.Spec.Ports {
			if svcPort.Port == candidate && strings.EqualFold(string(svcPort.Protocol), string(corev1.ProtocolTCP)) {
				return svcPort.Port
			}
		}
	}
	return firstTCPPort(svc)
}

func toolForServiceKind(kind environment.ServiceKind) string {
	return string(kind)
}

func routeForTool(tool, environmentName string) string {
	if tool == string(environment.ServiceKindRabbitMQ) {
		return "/rabbitmq/" + environmentName
	}
	return "/proxy/" + tool + "/" + environmentName
}

func isAdminUIServiceCandidate(svc *corev1.Service, kind environment.ServiceKind) bool {
	if isHeadlessService(svc) {
		return false
	}
	if explicitAdminUIEnabled(svc.Labels) {
		return true
	}

	name := strings.ToLower(strings.TrimSpace(svc.Name))
	labels := svc.Labels
	switch kind {
	case environment.ServiceKindMySQL:
		return (name == "phpmyadmin" || strings.EqualFold(labels["app.kubernetes.io/name"], "phpmyadmin")) && hasServicePort(svc, 80, 443)
	case environment.ServiceKindMongoDB:
		return (name == "mongo-express" || strings.EqualFold(labels["app"], "mongo-express") || strings.EqualFold(labels["app.kubernetes.io/name"], "mongo-express")) && hasServicePort(svc, 8081)
	case environment.ServiceKindRabbitMQ:
		return (name == "rabbitmq" || strings.EqualFold(labels["app.kubernetes.io/name"], "rabbitmq")) && hasRabbitMQManagementServicePort(svc)
	default:
		return false
	}
}

// hasRabbitMQManagementServicePort returns true if the service exposes a RabbitMQ
// management HTTP port — either by the standard port number 15672 or by a recognised
// management port name ("stats", "http-stats", "management", "http", …).
func hasRabbitMQManagementServicePort(svc *corev1.Service) bool {
	_, ok := rabbitmqManagementServicePort(svc)
	return ok
}

// rabbitmqManagementServicePort returns the TCP port number that serves the
// RabbitMQ management UI.  It prefers port 15672 by number, then falls back to
// any port whose name indicates a management/HTTP endpoint.
func rabbitmqManagementServicePort(svc *corev1.Service) (int32, bool) {
	if svc == nil {
		return 0, false
	}
	for _, port := range svc.Spec.Ports {
		if !strings.EqualFold(string(port.Protocol), string(corev1.ProtocolTCP)) {
			continue
		}
		if port.Port == 15672 {
			return port.Port, true
		}
	}
	for _, port := range svc.Spec.Ports {
		if !strings.EqualFold(string(port.Protocol), string(corev1.ProtocolTCP)) {
			continue
		}
		if isRabbitMQManagementPortNameDiscovery(port.Name) {
			return port.Port, true
		}
	}
	return 0, false
}

func isRabbitMQManagementPortNameDiscovery(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "stats", "http-stats", "management", "http-management", "http", "admin", "web":
		return true
	}
	return strings.Contains(lower, "management") || strings.Contains(lower, "stats")
}

func hasServicePort(svc *corev1.Service, ports ...int32) bool {
	for _, svcPort := range svc.Spec.Ports {
		if !strings.EqualFold(string(svcPort.Protocol), string(corev1.ProtocolTCP)) {
			continue
		}
		for _, port := range ports {
			if svcPort.Port == port {
				return true
			}
		}
	}
	return false
}

// knownApplicationServiceNames lists app-tier service names that are deliberately
// not classified as a database/queue tool. Matching services are silently skipped
// without a diagnostics warning.
var knownApplicationServiceNames = map[string]bool{
	"frontend": true,
	"backend":  true,
	"api":      true,
	"rest":     true,
	"nuxt":     true,
	"next":     true,
	"heimdall": true,
	"iris":     true,
	"web":      true,
	"app":      true,
}

func classifyService(svc *corev1.Service) (environment.ServiceKind, string, bool) {
	if svc == nil {
		return "", "", false
	}

	if kind, ok := serviceKindFromLabel(svc.Labels[environment.ServiceToolLabel]); ok {
		return kind, strings.TrimSpace(svc.Labels[environment.ServiceEnvironmentLabel]), true
	}

	if kind, ok := serviceKindFromLabel(svc.Labels[environment.ServiceKindLabel]); ok {
		return kind, strings.TrimSpace(svc.Labels[environment.ServiceEnvironmentLabel]), true
	}

	if hasOnlyExcludedQueuePorts(svc.Spec.Ports) {
		return "", "", false
	}

	if kind, envName, ok := parseService(svc.Name); ok {
		return kind, envName, true
	}

	if kind, ok := serviceKindFromStandardLabels(svc.Labels); ok {
		return kind, "", true
	}

	if kind, ok := serviceKindFromName(svc.Name); ok {
		return kind, "", true
	}

	if kind, ok := serviceKindFromPorts(svc.Spec.Ports); ok {
		return kind, "", true
	}

	return "", "", false
}

func explicitAdminUIEnabled(labels map[string]string) bool {
	return strings.EqualFold(strings.TrimSpace(labels[environment.AdminUIDiscoveryLabel]), "true")
}

func explicitProxyPort(svc *corev1.Service) (int32, bool) {
	raw := explicitProxyPortValue(svc)
	if raw == "" {
		return 0, false
	}
	parsed, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || parsed <= 0 || parsed > 65535 {
		return 0, false
	}
	return int32(parsed), true
}

func explicitProxyPortValue(svc *corev1.Service) string {
	if svc == nil {
		return ""
	}
	if value := strings.TrimSpace(svc.Annotations[environment.ServiceProxyPortAnnotation]); value != "" {
		return value
	}
	return strings.TrimSpace(svc.Labels[environment.AdminUIPortLabel])
}

func explicitProxyPortWarning(svc *corev1.Service) string {
	raw := explicitProxyPortValue(svc)
	if raw == "" {
		return ""
	}
	parsed, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || parsed <= 0 || parsed > 65535 {
		return fmt.Sprintf("%s/%s has invalid %s=%q", svc.Namespace, svc.Name, environment.ServiceProxyPortAnnotation, raw)
	}
	return ""
}

func serviceKindFromLabel(value string) (environment.ServiceKind, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case string(environment.ServiceKindMySQL), "mariadb", "phpmyadmin":
		return environment.ServiceKindMySQL, true
	case string(environment.ServiceKindMongoDB), "mongo", "mongo-express":
		return environment.ServiceKindMongoDB, true
	case string(environment.ServiceKindRabbitMQ), "rabbit":
		return environment.ServiceKindRabbitMQ, true
	case string(environment.ServiceKindRedis):
		return environment.ServiceKindRedis, true
	case string(environment.ServiceKindPostgres), "postgres":
		return environment.ServiceKindPostgres, true
	case string(environment.ServiceKindMemcache), "memcache":
		return environment.ServiceKindMemcache, true
	default:
		return "", false
	}
}

func serviceKindFromStandardLabels(labels map[string]string) (environment.ServiceKind, bool) {
	if len(labels) == 0 {
		return "", false
	}

	for _, value := range []string{
		labels["app.kubernetes.io/name"],
		labels["app.kubernetes.io/part-of"],
		labels["app"],
	} {
		if kind, ok := serviceKindFromName(value); ok {
			return kind, true
		}
	}

	return "", false
}

func serviceKindFromName(name string) (environment.ServiceKind, bool) {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "" {
		return "", false
	}

	switch {
	case normalized == "mysql" || strings.Contains(normalized, "phpmyadmin") || strings.Contains(normalized, "mariadb"):
		return environment.ServiceKindMySQL, true
	case normalized == "mongodb" || strings.Contains(normalized, "mongodb") || strings.Contains(normalized, "mongo-express"):
		return environment.ServiceKindMongoDB, true
	case normalized == "rabbitmq" || strings.Contains(normalized, "rabbitmq"):
		return environment.ServiceKindRabbitMQ, true
	case normalized == "redis" || strings.HasPrefix(normalized, "redis-") || strings.Contains(normalized, "-redis"):
		return environment.ServiceKindRedis, true
	case normalized == "postgresql" || strings.Contains(normalized, "postgresql") || normalized == "postgres":
		return environment.ServiceKindPostgres, true
	case normalized == "memcached" || strings.Contains(normalized, "memcached") || normalized == "memcache":
		return environment.ServiceKindMemcache, true
	default:
		return "", false
	}
}

func serviceKindFromPorts(ports []corev1.ServicePort) (environment.ServiceKind, bool) {
	for _, port := range ports {
		if !strings.EqualFold(string(port.Protocol), string(corev1.ProtocolTCP)) {
			continue
		}
		switch port.Port {
		case 3306:
			return environment.ServiceKindMySQL, true
		case 27017:
			return environment.ServiceKindMongoDB, true
		case 5672, 15672:
			return environment.ServiceKindRabbitMQ, true
		case 6379:
			return environment.ServiceKindRedis, true
		case 5432:
			return environment.ServiceKindPostgres, true
		case 11211:
			return environment.ServiceKindMemcache, true
		}
	}

	return "", false
}

func isHeadlessService(svc *corev1.Service) bool {
	if svc == nil {
		return false
	}
	clusterIP := strings.TrimSpace(svc.Spec.ClusterIP)
	name := strings.ToLower(strings.TrimSpace(svc.Name))
	return clusterIP == "" || strings.EqualFold(clusterIP, string(corev1.ClusterIPNone)) || strings.HasSuffix(name, "-headless")
}

func hasOnlyExcludedQueuePorts(ports []corev1.ServicePort) bool {
	hasTCPPort := false
	for _, port := range ports {
		if !strings.EqualFold(string(port.Protocol), string(corev1.ProtocolTCP)) {
			continue
		}
		hasTCPPort = true
		switch port.Port {
		case 4369, 25672:
			continue
		default:
			return false
		}
	}
	return hasTCPPort
}

func mapPorts(svc *corev1.Service) []environment.ServicePort {
	ports := make([]environment.ServicePort, 0, len(svc.Spec.Ports))
	for _, p := range svc.Spec.Ports {
		mapped := environment.ServicePort{
			Name:     p.Name,
			Protocol: string(p.Protocol),
			Port:     p.Port,
			NodePort: p.NodePort,
			TargetPort: func() string {
				target := p.TargetPort.String()
				if target == "" {
					target = strconv.FormatInt(int64(p.Port), 10)
				}
				return target
			}(),
		}
		ports = append(ports, mapped)
	}
	return ports
}

func parseService(name string) (environment.ServiceKind, string, bool) {
	parts := strings.SplitN(name, ".", 2)
	if len(parts) != 2 || parts[1] == "" {
		return "", "", false
	}

	var kind environment.ServiceKind
	switch parts[0] {
	case string(environment.ServiceKindMySQL):
		kind = environment.ServiceKindMySQL
	case string(environment.ServiceKindMongoDB):
		kind = environment.ServiceKindMongoDB
	case string(environment.ServiceKindRabbitMQ):
		kind = environment.ServiceKindRabbitMQ
	case string(environment.ServiceKindRedis):
		kind = environment.ServiceKindRedis
	case string(environment.ServiceKindPostgres):
		kind = environment.ServiceKindPostgres
	case string(environment.ServiceKindMemcache):
		kind = environment.ServiceKindMemcache
	default:
		return "", "", false
	}

	return kind, parts[1], true
}

func environmentFromServiceName(name string) (string, bool) {
	_, env, ok := parseService(name)
	return env, ok
}

func convertService(obj interface{}) (*corev1.Service, bool) {
	switch srv := obj.(type) {
	case *corev1.Service:
		return srv, true
	case cache.DeletedFinalStateUnknown:
		if service, ok := srv.Obj.(*corev1.Service); ok {
			return service, true
		}
	}
	return nil, false
}
