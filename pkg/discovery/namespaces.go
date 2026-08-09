package discovery

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
)

const (
	DefaultEnvironmentNamespaceLabel = "envpilot.io/environment"
	DefaultCacheSyncTimeout          = 10 * time.Second
)

type NamespaceDiscovery struct {
	client            kubernetes.Interface
	labelKey          string
	namespaceInformer cache.SharedIndexInformer
	runMu             sync.Mutex
	runCancel         context.CancelFunc
	mu                sync.RWMutex
	environments      map[string]environment.Environment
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

type ListOptions struct {
	LabelKey    string
	SyncTimeout time.Duration
	Logger      *zap.Logger
	Watchdog    WatchdogOptions
}

func NewNamespaceDiscovery(client kubernetes.Interface, opts ListOptions) *NamespaceDiscovery {
	labelKey := DefaultEnvironmentNamespaceLabel
	if opts.LabelKey != "" {
		labelKey = opts.LabelKey
	}

	syncTimeout := DefaultCacheSyncTimeout
	if opts.SyncTimeout > 0 {
		syncTimeout = opts.SyncTimeout
	}

	return &NamespaceDiscovery{
		client:       client,
		labelKey:     labelKey,
		environments: map[string]environment.Environment{},
		watchdog:     normalizeWatchdogOptions(opts.Watchdog),
		SyncTimeout:  syncTimeout,
		logger:       configuredLogger(opts.Logger),
	}
}

func (d *NamespaceDiscovery) Start(ctx context.Context) error {
	if err := d.restartInformer(ctx, "initial_start"); err != nil {
		return err
	}
	startInformerWatchdog(ctx, "namespaces", d.watchdog, d.logger, d.lastInformerEventAt, d.watchdogRestartCount, d.restartInformer)
	return nil
}

func (d *NamespaceDiscovery) restartInformer(ctx context.Context, reason string) error {
	d.runMu.Lock()
	defer d.runMu.Unlock()

	logger := d.logger
	startedAt := time.Now()
	logger.Info("starting namespace discovery",
		zap.String("namespace_label", d.labelKey),
		zap.Duration("sync_timeout", d.SyncTimeout),
		zap.String("reason", reason),
	)

	if d.runCancel != nil {
		d.runCancel()
		d.runCancel = nil
	}

	informer := d.newNamespaceInformer()
	_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    d.handleAdd,
		UpdateFunc: d.handleUpdate,
		DeleteFunc: d.handleDelete,
	})

	runCtx, cancel := context.WithCancel(ctx)
	d.runCancel = cancel
	d.namespaceInformer = informer

	go informer.Run(runCtx.Done())

	select {
	case ok := <-waitForCacheSync(runCtx.Done(), informer.HasSynced):
		if !ok {
			logger.Warn("namespace informer sync failed")
			cancel()
			return fmt.Errorf("namespace informer failed to sync")
		}
		d.markSynced(startedAt)
		d.markWatchdogRestart(reason)
		logger.Info("namespace discovery synced", zap.String("reason", reason))
		return nil
	case <-time.After(d.SyncTimeout):
		logger.Warn("namespace discovery timed out waiting for cache sync", zap.Duration("timeout", d.SyncTimeout))
		cancel()
		return fmt.Errorf("namespace informer sync timeout after %s", d.SyncTimeout)
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

func (d *NamespaceDiscovery) newNamespaceInformer() cache.SharedIndexInformer {
	factory := informers.NewSharedInformerFactoryWithOptions(
		d.client,
		DefaultInformerResyncPeriod,
		informers.WithTweakListOptions(func(opts *metav1.ListOptions) {
			applyInformerWatchTimeout(opts)
			opts.LabelSelector = labels.Set{d.labelKey: "true"}.AsSelector().String()
		}),
	)
	return factory.Core().V1().Namespaces().Informer()
}

func waitForCacheSync(stopCh <-chan struct{}, hasSynced ...cache.InformerSynced) <-chan bool {
	ch := make(chan bool, 1)
	go func() {
		defer close(ch)
		ch <- cache.WaitForCacheSync(stopCh, hasSynced...)
	}()
	return ch
}

func (d *NamespaceDiscovery) List() []environment.Environment {
	d.mu.RLock()
	defer d.mu.RUnlock()

	out := make([]environment.Environment, 0, len(d.environments))
	for _, env := range d.environments {
		item := env
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

func (d *NamespaceDiscovery) Count() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.environments)
}

func (d *NamespaceDiscovery) Diagnostics() InformerDiagnostics {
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

func (d *NamespaceDiscovery) lastInformerEventAt() time.Time {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.lastEventAt
}

func (d *NamespaceDiscovery) watchdogRestartCount() int {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.watchdogRestarts
}

func (d *NamespaceDiscovery) handleAdd(obj interface{}) {
	ns, ok := convertNamespace(obj)
	if ns == nil || !ok {
		d.logger.Warn("failed to parse added namespace event")
		return
	}
	env, ok := toEnvironment(ns, d.labelKey)
	if !ok {
		d.logger.Debug("namespace does not match environment label", zap.String("namespace", ns.Name))
		return
	}
	d.logger.Debug("adding namespace environment", zap.String("environment", env.Name))
	d.set(env)
}

func (d *NamespaceDiscovery) handleUpdate(_, newObj interface{}) {
	ns, ok := convertNamespace(newObj)
	if ns == nil || !ok {
		d.logger.Warn("failed to parse updated namespace event")
		return
	}
	env, ok := toEnvironment(ns, d.labelKey)
	if !ok {
		// If label is removed on update, remove from cache.
		if ns != nil {
			d.logger.Info("namespace no longer matches environment label; removing",
				zap.String("namespace", ns.Name))
			d.delete(ns.Name)
		}
		return
	}
	d.logger.Debug("updating namespace environment", zap.String("environment", env.Name))
	d.set(env)
}

func (d *NamespaceDiscovery) handleDelete(obj interface{}) {
	ns, ok := convertNamespace(obj)
	if ok && ns != nil {
		d.logger.Info("namespace removed", zap.String("namespace", ns.Name))
		d.delete(ns.Name)
		return
	}

	tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
	if !ok || tombstone.Obj == nil {
		return
	}
	if ns, ok := tombstone.Obj.(*corev1.Namespace); ok && ns != nil {
		d.logger.Info("namespace removed via tombstone", zap.String("namespace", ns.Name))
		d.delete(ns.Name)
	}
}

func (d *NamespaceDiscovery) set(env environment.Environment) {
	d.mu.Lock()
	defer d.mu.Unlock()
	copyEnv := environment.Environment{
		Name:        env.Name,
		Labels:      copyMap(env.Labels),
		Annotations: copyMap(env.Annotations),
		CreatedAt:   env.CreatedAt,
	}
	d.environments[env.Name] = copyEnv
	d.lastEventAt = time.Now().UTC()
}

func (d *NamespaceDiscovery) delete(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.environments[name]; exists {
		d.logger.Info("removing namespace from cache", zap.String("namespace", name))
	}
	delete(d.environments, name)
	d.lastEventAt = time.Now().UTC()
}

func (d *NamespaceDiscovery) markSynced(startedAt time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.synced = true
	d.lastSyncAt = time.Now().UTC()
	d.syncDuration = time.Since(startedAt)
	if d.lastEventAt.IsZero() {
		d.lastEventAt = d.lastSyncAt
	}
}

func (d *NamespaceDiscovery) markWatchdogRestart(reason string) {
	if reason == "" || reason == "initial_start" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.watchdogRestarts++
	d.watchdogRestartAt = time.Now().UTC()
	d.watchdogReason = reason
	metrics.RecordInformerWatchdogRestart("namespace")
}

func configuredLogger(logger *zap.Logger) *zap.Logger {
	if logger == nil {
		return zap.NewNop()
	}
	return logger
}

func toEnvironment(ns *corev1.Namespace, labelKey string) (environment.Environment, bool) {
	if ns == nil {
		return environment.Environment{}, false
	}
	value, ok := ns.Labels[labelKey]
	if !ok || value != "true" {
		return environment.Environment{}, false
	}

	return environment.Environment{
		Name:        ns.Name,
		Labels:      copyMap(ns.Labels),
		Annotations: copyMap(ns.Annotations),
		CreatedAt:   ns.CreationTimestamp.Time,
	}, true
}

func copyMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return map[string]string{}
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func convertNamespace(obj interface{}) (*corev1.Namespace, bool) {
	switch ns := obj.(type) {
	case *corev1.Namespace:
		return ns, true
	case cache.DeletedFinalStateUnknown:
		if namespace, ok := ns.Obj.(*corev1.Namespace); ok {
			return namespace, true
		}
	}
	return nil, false
}
