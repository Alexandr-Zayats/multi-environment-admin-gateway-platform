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

type AdminUIDiscovery struct {
	client            kubernetes.Interface
	adminUIInformer   cache.SharedIndexInformer
	runMu             sync.Mutex
	runCancel         context.CancelFunc
	mu                sync.RWMutex
	adminUIByEnv      map[string]map[string]environment.AdminUI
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

type AdminUIDiscoveryOptions struct {
	SyncTimeout       time.Duration
	EnvironmentLookup func(string) bool
	Logger            *zap.Logger
	Watchdog          WatchdogOptions
}

func NewAdminUIDiscovery(client kubernetes.Interface, opts AdminUIDiscoveryOptions) *AdminUIDiscovery {
	syncTimeout := DefaultCacheSyncTimeout
	if opts.SyncTimeout > 0 {
		syncTimeout = opts.SyncTimeout
	}

	return &AdminUIDiscovery{
		client:            client,
		adminUIByEnv:      map[string]map[string]environment.AdminUI{},
		environmentLookup: opts.EnvironmentLookup,
		watchdog:          normalizeWatchdogOptions(opts.Watchdog),
		SyncTimeout:       syncTimeout,
		logger:            configuredLogger(opts.Logger),
	}
}

func (d *AdminUIDiscovery) Start(ctx context.Context) error {
	if err := d.restartInformer(ctx, "initial_start"); err != nil {
		return err
	}
	startInformerWatchdog(ctx, "admin-ui", d.watchdog, d.logger, d.lastInformerEventAt, d.watchdogRestartCount, d.restartInformer)
	return nil
}

func (d *AdminUIDiscovery) restartInformer(ctx context.Context, reason string) error {
	d.runMu.Lock()
	defer d.runMu.Unlock()

	logger := d.logger
	startedAt := time.Now()
	logger.Info("starting admin UI discovery", zap.Duration("sync_timeout", d.SyncTimeout), zap.String("reason", reason))

	if d.runCancel != nil {
		d.runCancel()
		d.runCancel = nil
	}

	informer := d.newAdminUIInformer()
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    d.handleAdd,
		UpdateFunc: d.handleUpdate,
		DeleteFunc: d.handleDelete,
	})

	runCtx, cancel := context.WithCancel(ctx)
	d.runCancel = cancel
	d.adminUIInformer = informer

	go informer.Run(runCtx.Done())

	select {
	case ok := <-waitForCacheSync(runCtx.Done(), informer.HasSynced):
		if !ok {
			logger.Warn("admin UI informer sync failed")
			cancel()
			return fmt.Errorf("admin UI informer failed to sync")
		}
		d.markSynced(startedAt)
		d.markWatchdogRestart(reason)
		logger.Info("admin UI discovery synced", zap.String("reason", reason))
		return nil
	case <-time.After(d.SyncTimeout):
		logger.Warn("admin UI discovery timed out waiting for cache sync", zap.Duration("timeout", d.SyncTimeout))
		cancel()
		return fmt.Errorf("admin UI informer sync timeout after %s", d.SyncTimeout)
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (d *AdminUIDiscovery) newAdminUIInformer() cache.SharedIndexInformer {
	factory := informers.NewSharedInformerFactoryWithOptions(
		d.client,
		DefaultInformerResyncPeriod,
		informers.WithTweakListOptions(func(opts *metav1.ListOptions) {
			applyInformerWatchTimeout(opts)
		}),
	)
	return factory.Core().V1().Services().Informer()
}

func (d *AdminUIDiscovery) ListByEnvironment(environmentName string) []environment.AdminUI {
	if environmentName == "" {
		return []environment.AdminUI{}
	}

	d.mu.RLock()
	defer d.mu.RUnlock()

	items, exists := d.adminUIByEnv[environmentName]
	if !exists {
		return []environment.AdminUI{}
	}

	out := make([]environment.AdminUI, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (d *AdminUIDiscovery) Count() int {
	d.mu.RLock()
	defer d.mu.RUnlock()

	total := 0
	for _, adminUIs := range d.adminUIByEnv {
		total += len(adminUIs)
	}
	return total
}

func (d *AdminUIDiscovery) Diagnostics() InformerDiagnostics {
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

func (d *AdminUIDiscovery) lastInformerEventAt() time.Time {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lastEventAt
}

func (d *AdminUIDiscovery) watchdogRestartCount() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.watchdogRestarts
}

func (d *AdminUIDiscovery) handleAdd(obj interface{}) {
	svc, ok := convertService(obj)
	if !ok || svc == nil {
		d.logger.Warn("failed to parse added service for admin UI discovery")
		return
	}

	adminUI, ok := adminUIFromService(svc, d.environmentLookup)
	if !ok {
		d.logger.Debug("ignoring non-administrative service", zap.String("service", svc.Name), zap.String("namespace", svc.Namespace))
		return
	}

	d.logger.Debug("adding admin UI", zap.String("service", adminUI.Name), zap.String("environment", adminUI.Environment), zap.String("targetService", adminUI.ServiceName))
	d.set(adminUI)
}

func (d *AdminUIDiscovery) handleUpdate(_, newObj interface{}) {
	svc, ok := convertService(newObj)
	if !ok || svc == nil {
		d.logger.Warn("failed to parse updated service for admin UI discovery")
		return
	}

	adminUI, ok := adminUIFromService(svc, d.environmentLookup)
	if !ok {
		d.logger.Info("admin UI label removed; removing cached entry", zap.String("service", svc.Name), zap.String("namespace", svc.Namespace))
		d.deleteFromNamespace(svc.Namespace, svc.Name)
		return
	}

	d.logger.Debug("updating admin UI", zap.String("service", adminUI.Name), zap.String("environment", adminUI.Environment), zap.String("targetService", adminUI.ServiceName))
	d.set(adminUI)
}

func (d *AdminUIDiscovery) handleDelete(obj interface{}) {
	svc, ok := convertService(obj)
	if ok && svc != nil {
		d.logger.Info("admin UI service removed", zap.String("service", svc.Name), zap.String("namespace", svc.Namespace))
		d.deleteFromNamespace(svc.Namespace, svc.Name)
		return
	}

	tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
	if !ok || tombstone.Obj == nil {
		return
	}

	if svc, ok := tombstone.Obj.(*corev1.Service); ok && svc != nil {
		d.logger.Info("admin UI service removed via tombstone", zap.String("service", svc.Name), zap.String("namespace", svc.Namespace))
		d.deleteFromNamespace(svc.Namespace, svc.Name)
	}
}

func (d *AdminUIDiscovery) set(adminUI environment.AdminUI) {
	d.mu.Lock()
	defer d.mu.Unlock()

	existing, ok := d.adminUIByEnv[adminUI.Environment]
	if !ok {
		existing = map[string]environment.AdminUI{}
		d.adminUIByEnv[adminUI.Environment] = existing
	}

	existing[adminUI.Namespace+"/"+adminUI.Name] = adminUI
	d.lastEventAt = time.Now().UTC()
}

func (d *AdminUIDiscovery) deleteFromNamespace(namespace, name string) {
	d.mu.Lock()
	defer d.mu.Unlock()

	key := namespace + "/" + name

	for _, adminUIs := range d.adminUIByEnv {
		delete(adminUIs, key)
	}

	for environmentName, adminUIs := range d.adminUIByEnv {
		if len(adminUIs) == 0 {
			delete(d.adminUIByEnv, environmentName)
		}
	}
	d.lastEventAt = time.Now().UTC()
}

func (d *AdminUIDiscovery) markSynced(startedAt time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.synced = true
	d.lastSyncAt = time.Now().UTC()
	d.syncDuration = time.Since(startedAt)
	if d.lastEventAt.IsZero() {
		d.lastEventAt = d.lastSyncAt
	}
}

func (d *AdminUIDiscovery) markWatchdogRestart(reason string) {
	if reason == "" || reason == "initial_start" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.watchdogRestarts++
	d.watchdogRestartAt = time.Now().UTC()
	d.watchdogReason = reason
	metrics.RecordInformerWatchdogRestart("admin-ui")
}

func adminUIFromService(svc *corev1.Service, environmentLookup func(string) bool) (environment.AdminUI, bool) {
	enabled := strings.EqualFold(strings.TrimSpace(svc.Labels[environment.AdminUIDiscoveryLabel]), "true")

	environmentName := strings.TrimSpace(svc.Namespace)
	if environmentName == "" {
		return environment.AdminUI{}, false
	}
	if environmentLookup != nil && !environmentLookup(environmentName) {
		return environment.AdminUI{}, false
	}
	if isHeadlessOrUnaddressableService(svc) {
		return environment.AdminUI{}, false
	}

	fallback, hasFallback := fallbackAdminUIFromService(svc)
	if !enabled && !hasFallback {
		return environment.AdminUI{}, false
	}

	serviceName := strings.TrimSpace(svc.Labels[environment.AdminUIServiceLabel])
	if serviceName == "" {
		serviceName = fallback.serviceName
	}
	if serviceName == "" {
		serviceName = strings.TrimSpace(svc.Name)
	}

	path := strings.TrimSpace(svc.Labels[environment.AdminUIPathLabel])
	if path == "" {
		path = fallback.path
	}
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}

	port := selectAdminUIServicePort(svc)
	if strings.TrimSpace(svc.Annotations[environment.ServiceProxyPortAnnotation]) == "" &&
		strings.TrimSpace(svc.Labels[environment.AdminUIPortLabel]) == "" &&
		fallback.port > 0 {
		port = fallback.port
	}

	name := fallback.name
	if displayName := strings.TrimSpace(svc.Annotations[environment.ServiceDisplayNameAnnotation]); displayName != "" {
		name = displayName
	}
	if name == "" {
		name = strings.TrimSpace(svc.Name)
	}

	return environment.AdminUI{
		Name:        name,
		Environment: environmentName,
		Namespace:   strings.TrimSpace(svc.Namespace),
		ServiceName: serviceName,
		ClusterIP:   strings.TrimSpace(svc.Spec.ClusterIP),
		Port:        port,
		Path:        path,
		Labels:      copyMap(svc.Labels),
		Annotations: copyMap(svc.Annotations),
	}, true
}

type fallbackAdminUI struct {
	name        string
	serviceName string
	port        int32
	path        string
}

func fallbackAdminUIFromService(svc *corev1.Service) (fallbackAdminUI, bool) {
	if svc == nil {
		return fallbackAdminUI{}, false
	}

	name := strings.ToLower(strings.TrimSpace(svc.Name))
	labels := svc.Labels
	appName := strings.ToLower(strings.TrimSpace(labels["app.kubernetes.io/name"]))
	app := strings.ToLower(strings.TrimSpace(labels["app"]))

	switch {
	case appName == "phpmyadmin" || name == "phpmyadmin":
		port, ok := firstMatchingServicePort(svc, "http", 80, 443)
		if !ok {
			return fallbackAdminUI{}, false
		}
		return fallbackAdminUI{name: "phpmyadmin", serviceName: strings.TrimSpace(svc.Name), port: port, path: "/"}, true
	case app == "mongo-express" || name == "mongo-express":
		port, ok := firstMatchingServicePort(svc, "http", 8081)
		if !ok {
			return fallbackAdminUI{}, false
		}
		return fallbackAdminUI{name: "mongo-express", serviceName: strings.TrimSpace(svc.Name), port: port, path: "/"}, true
	case appName == "rabbitmq" || name == "rabbitmq":
		port, ok := rabbitmqManagementServicePort(svc)
		if !ok {
			return fallbackAdminUI{}, false
		}
		return fallbackAdminUI{name: "rabbitmq-management", serviceName: strings.TrimSpace(svc.Name), port: port, path: "/"}, true
	default:
		return fallbackAdminUI{}, false
	}
}

func isHeadlessOrUnaddressableService(svc *corev1.Service) bool {
	return isHeadlessService(svc)
}

func selectAdminUIServicePort(svc *corev1.Service) int32 {
	labelPort := strings.TrimSpace(svc.Annotations[environment.ServiceProxyPortAnnotation])
	if labelPort == "" {
		labelPort = strings.TrimSpace(svc.Labels[environment.AdminUIPortLabel])
	}
	if labelPort != "" {
		parsedPort, err := strconv.ParseInt(labelPort, 10, 32)
		if err == nil && parsedPort > 0 && parsedPort <= 65535 {
			return int32(parsedPort)
		}
	}

	for _, port := range svc.Spec.Ports {
		if strings.EqualFold(string(port.Protocol), "TCP") && port.Port > 0 {
			return port.Port
		}
	}

	return 80
}

func firstMatchingServicePort(svc *corev1.Service, preferredName string, preferredPorts ...int32) (int32, bool) {
	if svc == nil {
		return 0, false
	}

	for _, port := range svc.Spec.Ports {
		if !strings.EqualFold(string(port.Protocol), string(corev1.ProtocolTCP)) {
			continue
		}
		if preferredName != "" && strings.EqualFold(port.Name, preferredName) {
			return port.Port, true
		}
	}

	for _, preferred := range preferredPorts {
		for _, port := range svc.Spec.Ports {
			if strings.EqualFold(string(port.Protocol), string(corev1.ProtocolTCP)) && port.Port == preferred {
				return port.Port, true
			}
		}
	}

	return 0, false
}
