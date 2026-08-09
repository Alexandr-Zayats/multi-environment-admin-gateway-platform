package metrics

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

const (
	httpRequestMethodLabel = "method"
	httpRequestPathLabel   = "path"
	httpRequestStatusLabel = "status"
	authActionLabel        = "action"
	authResultLabel        = "result"
	healthEndpointLabel    = "endpoint"
	healthResultLabel      = "result"
	proxyEnvironmentLabel  = "environment"
	proxyTargetLabel       = "target"
	proxyWebsocketLabel    = "websocket"
	proxyErrorLabel        = "error"
	serviceKindLabel       = "kind"
	informerLabel          = "informer"
)

var (
	initOnce                   sync.Once
	activeProxyWebsocketsMu    sync.RWMutex
	activeProxyWebsocketsTotal float64

	httpRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total number of HTTP requests served by the gateway.",
		}, []string{httpRequestMethodLabel, httpRequestPathLabel, httpRequestStatusLabel})
	httpRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "gateway",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request duration in seconds.",
			Buckets:   prometheus.DefBuckets,
		}, []string{httpRequestMethodLabel, httpRequestPathLabel, httpRequestStatusLabel})

	authRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "auth",
			Name:      "requests_total",
			Help:      "Authentication endpoint request results by action and status.",
		}, []string{authActionLabel, authResultLabel})

	healthRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "health",
			Name:      "requests_total",
			Help:      "Health and operational status request results by endpoint.",
		}, []string{healthEndpointLabel, healthResultLabel})

	proxyRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "proxy",
			Name:      "requests_total",
			Help:      "Total proxied requests by target, environment and websocket mode.",
		}, []string{proxyTargetLabel, proxyEnvironmentLabel, proxyWebsocketLabel})
	proxyRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "gateway",
			Subsystem: "proxy",
			Name:      "request_duration_seconds",
			Help:      "Proxy request duration in seconds.",
			Buckets:   prometheus.DefBuckets,
		}, []string{proxyTargetLabel, proxyEnvironmentLabel, proxyWebsocketLabel})
	proxyRequestErrors = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "proxy",
			Name:      "errors_total",
			Help:      "Proxy resolution or forwarding errors.",
		}, []string{proxyTargetLabel, proxyEnvironmentLabel, proxyErrorLabel})
	proxyWebsocketConnections = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "proxy",
			Name:      "websocket_connections",
			Help:      "Active websocket proxy connections.",
		}, []string{proxyTargetLabel, proxyEnvironmentLabel})
	proxyCacheRebuildDuration = prometheus.NewHistogram(
		prometheus.HistogramOpts{
			Namespace: "gateway",
			Subsystem: "proxy_cache",
			Name:      "rebuild_duration_seconds",
			Help:      "Duration of proxy route cache rebuild operations.",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0},
		},
	)
	proxyCacheHitsTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "proxy_cache",
			Name:      "hits_total",
			Help:      "Total number of proxy route cache hits.",
		},
	)
	proxyCacheMissesTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "proxy_cache",
			Name:      "misses_total",
			Help:      "Total number of proxy route cache misses.",
		},
	)
	proxyCacheActiveRoutes = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "proxy_cache",
			Name:      "active_routes",
			Help:      "Current number of active proxy routes in cache.",
		},
	)
	proxyCacheLastRebuildTimestamp = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "proxy_cache",
			Name:      "last_rebuild_timestamp_seconds",
			Help:      "Unix timestamp of the last proxy cache rebuild.",
		},
	)

	activeMysqlSessions = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "mysql",
			Name:      "active_sessions",
			Help:      "Active tracked MySQL console sessions.",
		},
	)
	activeMongoSessions = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "mongo",
			Name:      "active_sessions",
			Help:      "Active tracked MongoDB console sessions.",
		},
	)
	activeMongoInstances = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "mongo",
			Name:      "active_instances",
			Help:      "Active spawned MongoDB console instances.",
		},
	)

	environmentCount = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "discovery",
			Name:      "environment_total",
			Help:      "Total discovered environments.",
		},
	)
	serviceCount = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "discovery",
			Name:      "service_total",
			Help:      "Discovered services by kind.",
		}, []string{serviceKindLabel})
	informerLastEventAge = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "informer",
			Name:      "last_event_age_seconds",
			Help:      "Age in seconds of the latest observed Kubernetes informer event.",
		}, []string{informerLabel})
	informerSynced = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "informer",
			Name:      "synced",
			Help:      "Whether the informer has completed initial sync (1=synced, 0=not synced).",
		}, []string{informerLabel})
	informerWatchdogRestartsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "gateway",
			Subsystem: "informer",
			Name:      "watchdog_restarts_total",
			Help:      "Total successful Kubernetes informer restarts triggered by the watchdog.",
		}, []string{informerLabel})

	sessionStoreMode = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "gateway",
			Subsystem: "session",
			Name:      "store_mode",
			Help:      "Active session store backend (1=active). Labels: redis, memory.",
		}, []string{"mode"})
)

func Register() {
	initOnce.Do(func() {
		prometheus.MustRegister(
			httpRequestsTotal,
			httpRequestDuration,
			authRequestsTotal,
			healthRequestsTotal,
			proxyRequestsTotal,
			proxyRequestDuration,
			proxyRequestErrors,
			proxyWebsocketConnections,
			proxyCacheRebuildDuration,
			proxyCacheHitsTotal,
			proxyCacheMissesTotal,
			proxyCacheActiveRoutes,
			proxyCacheLastRebuildTimestamp,
			activeMysqlSessions,
			activeMongoSessions,
			activeMongoInstances,
			environmentCount,
			serviceCount,
			informerLastEventAge,
			informerSynced,
			informerWatchdogRestartsTotal,
			sessionStoreMode,
		)
	})
}

func RecordHTTPRequest(method, path string, status int, duration time.Duration) {
	Register()
	statusLabel := strconv.Itoa(status)
	normalizedPath := NormalizeHTTPPath(path)
	httpRequestsTotal.WithLabelValues(method, normalizedPath, statusLabel).Inc()
	httpRequestDuration.WithLabelValues(method, normalizedPath, statusLabel).Observe(duration.Seconds())
}

func RecordHealthRequest(endpoint, result string) {
	Register()
	endpoint = strings.ToLower(strings.TrimSpace(endpoint))
	if endpoint == "" {
		endpoint = "unknown"
	}
	result = strings.ToLower(strings.TrimSpace(result))
	if result == "" {
		result = "unknown"
	}
	healthRequestsTotal.WithLabelValues(endpoint, result).Inc()
}

func RecordProxyRequest(environment, target string, websocket bool, status int, duration time.Duration) {
	Register()
	ws := strconv.FormatBool(websocket)
	proxyRequestsTotal.WithLabelValues(target, environment, ws).Inc()
	proxyRequestDuration.WithLabelValues(target, environment, ws).Observe(duration.Seconds())
}

func RecordProxyError(environment, target, reason string) {
	Register()
	proxyRequestErrors.WithLabelValues(target, environment, normalizeProxyError(reason)).Inc()
}

func UpdateProxyWebsocketConnections(environment, target string, delta float64) {
	Register()
	proxyWebsocketConnections.WithLabelValues(target, environment).Add(delta)
	activeProxyWebsocketsMu.Lock()
	defer activeProxyWebsocketsMu.Unlock()
	activeProxyWebsocketsTotal += delta
	if activeProxyWebsocketsTotal < 0 {
		activeProxyWebsocketsTotal = 0
	}
}

func RecordProxyCacheRebuildDuration(duration time.Duration) {
	Register()
	proxyCacheRebuildDuration.Observe(duration.Seconds())
}

func RecordProxyCacheHit() {
	Register()
	proxyCacheHitsTotal.Inc()
}

func RecordProxyCacheMiss() {
	Register()
	proxyCacheMissesTotal.Inc()
}

func SetProxyCacheActiveRoutes(total int) {
	Register()
	if total < 0 {
		total = 0
	}
	proxyCacheActiveRoutes.Set(float64(total))
}

func SetProxyCacheLastRebuildTimestamp(ts time.Time) {
	Register()
	if ts.IsZero() {
		proxyCacheLastRebuildTimestamp.Set(0)
		return
	}
	proxyCacheLastRebuildTimestamp.Set(float64(ts.UTC().Unix()))
}

func ActiveProxyWebsocketConnections() int {
	activeProxyWebsocketsMu.RLock()
	defer activeProxyWebsocketsMu.RUnlock()
	return int(activeProxyWebsocketsTotal)
}

func RecordAuth(action, result string) {
	Register()
	action = strings.ToLower(strings.TrimSpace(action))
	if action == "" {
		action = "unknown"
	}
	result = strings.ToLower(strings.TrimSpace(result))
	if result == "" {
		result = "unknown"
	}
	authRequestsTotal.WithLabelValues(action, result).Inc()
}

func SetActiveSessions(mysqlSessions, mongoSessions, mongoInstances int) {
	Register()
	activeMysqlSessions.Set(float64(mysqlSessions))
	activeMongoSessions.Set(float64(mongoSessions))
	activeMongoInstances.Set(float64(mongoInstances))
}

func SetDiscoveryCounts(environmentTotal int, serviceTotals map[string]int) {
	Register()
	environmentCount.Set(float64(environmentTotal))

	knownKinds := []string{"mysql", "mongodb", "rabbitmq", "redis"}
	for _, kind := range knownKinds {
		count := 0
		if value, ok := serviceTotals[kind]; ok {
			count = value
		}
		serviceCount.WithLabelValues(kind).Set(float64(count))
	}

	for kind, value := range serviceTotals {
		isKnown := false
		for _, known := range knownKinds {
			if kind == known {
				isKnown = true
				break
			}
		}
		if isKnown {
			continue
		}
		serviceCount.WithLabelValues("other:" + kind).Set(float64(value))
	}
}

func SetInformerLastEventAge(informer string, ageSeconds float64) {
	Register()
	informer = strings.ToLower(strings.TrimSpace(informer))
	if informer == "" {
		informer = "unknown"
	}
	if ageSeconds < 0 {
		ageSeconds = 0
	}
	informerLastEventAge.WithLabelValues(informer).Set(ageSeconds)
}

func SetInformerSynced(informer string, synced bool) {
	Register()
	informer = strings.ToLower(strings.TrimSpace(informer))
	if informer == "" {
		informer = "unknown"
	}
	value := 0.0
	if synced {
		value = 1
	}
	informerSynced.WithLabelValues(informer).Set(value)
}

func RecordInformerWatchdogRestart(informer string) {
	Register()
	informer = strings.ToLower(strings.TrimSpace(informer))
	if informer == "" {
		informer = "unknown"
	}
	informerWatchdogRestartsTotal.WithLabelValues(informer).Inc()
}

func NormalizeHTTPPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return "/"
	}

	if strings.HasPrefix(path, "/api/admin/mysql/console/") {
		return "/api/admin/mysql/console/{environment}/proxy"
	}
	if strings.HasPrefix(path, "/api/admin/mongodb/console/") {
		return "/api/admin/mongodb/console/{environment}/proxy"
	}
	if strings.HasPrefix(path, "/api/proxy/") {
		return "/api/proxy/{environment}/{target}"
	}
	if strings.HasPrefix(path, "/proxy/") {
		return "/proxy/{target}/{environment}"
	}
	if strings.HasPrefix(path, "/rabbitmq/") {
		return "/rabbitmq/{environment}"
	}
	if strings.HasPrefix(path, "/api/auth/") {
		return "/api/auth/{action}"
	}
	if strings.HasPrefix(path, "/health") {
		return "/health"
	}
	if path == "/" {
		return "/"
	}

	return path
}

func normalizeProxyError(reason string) string {
	reason = strings.ToLower(strings.TrimSpace(reason))
	if reason == "" {
		return "unknown"
	}
	if len(reason) > 60 {
		return reason[:60]
	}
	return reason
}

func SetSessionStoreMode(mode string) {
	Register()
	for _, m := range []string{"redis", "memory"} {
		if m == mode {
			sessionStoreMode.WithLabelValues(m).Set(1)
		} else {
			sessionStoreMode.WithLabelValues(m).Set(0)
		}
	}
}
