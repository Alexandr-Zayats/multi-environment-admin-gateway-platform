package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/audit"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"

	authpkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/auth"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	inventorypkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/inventory"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logviewer"
	memcachedconsole "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/memcachedconsole"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	mongoexpress "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/mongoexpress"
	mysqlconsole "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/mysqlconsole"
	pgconsole "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/pgconsole"
	proxypkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/proxy"
	rabbitmqconsole "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/rabbitmqconsole"
	redisconsole "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/redisconsole"
	secretbroker "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/secretbroker"
	securitypkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/security"
	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/discovery"
	kubernetesclient "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/kubernetes"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func Run(ctx context.Context, cfg *config.Config, logger *zap.Logger) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if logger == nil {
		logger, _ = zap.NewProduction()
	}
	if cfg == nil {
		return fmt.Errorf("config is required")
	}

	var k8sClient *kubernetesclient.Client
	var k8sInitErr error
	var environments func() []environment.Environment
	var environmentServices func(string) []environment.Service
	var adminUIByEnv func(string) []environment.AdminUI
	var environmentLookup func(string) bool
	var authManager *authpkg.Manager
	var proxyEngine http.Handler
	var mysqlConsoleManager *mysqlconsole.Handler
	var mongoConsoleManager *mongoexpress.Handler
	var rabbitmqConsoleManager *rabbitmqconsole.Handler
	var redisConsoleManager *redisconsole.Handler
	var pgConsoleManager *pgconsole.Handler
	var memcachedConsoleManager *memcachedconsole.Handler
	var logsViewer *logviewer.Handler
	var secretsBroker *secretbroker.Broker
	var auditPipeline *audit.Pipeline
	var namespaceDiscovery *discovery.NamespaceDiscovery
	var serviceDiscovery *discovery.ServiceDiscovery
	var adminUIDiscovery *discovery.AdminUIDiscovery
	var healthDiscovery *discovery.HealthDiscovery

	grouper := environment.NewGrouper(environment.GroupingConfig{
		Enabled:   cfg.Discovery.Grouping.Enabled,
		Separator: cfg.Discovery.Grouping.Separator,
	})

	sessionStore, err := NewSessionStore(ctx, cfg, logger)
	if err != nil {
		logger.Fatal("session store initialization failed", zap.Error(err))
	}
	defer func() {
		if err := sessionStore.Close(); err != nil {
			logger.Warn("session store close failed", zap.Error(err))
		}
	}()

	auditPipeline, err = newAuditPipeline(cfg, logger)
	if err != nil {
		logger.Fatal("audit initialization failed", zap.Error(err))
	}
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := auditPipeline.Close(shutdownCtx); err != nil {
			logger.Warn("audit pipeline close failed", zap.Error(err))
		}
	}()

	authSvc, err := NewAuthService(ctx, cfg, logger, auditPipeline)
	if err != nil {
		logger.Fatal("auth initialization failed", zap.Error(err))
	}
	if authSvc != nil {
		authManager = authSvc.Manager
	}

	kubernetesConnectTimeout := 5 * time.Second
	informerWatchdog := discovery.WatchdogOptions{
		Enabled:    cfg.Kubernetes.InformerWatchdogEnabled,
		Interval:   discovery.DefaultInformerWatchdogInterval,
		StaleAfter: discovery.DefaultInformerWatchdogStaleAfter,
	}

	if cfg.Kubernetes.Enabled {
		retryDelay, err := time.ParseDuration(cfg.Kubernetes.RetryDelay)
		if err != nil {
			logger.Fatal("invalid kubernetes.retry_delay", zap.Error(err))
		}
		kubernetesConnectTimeout, err = time.ParseDuration(cfg.Kubernetes.ConnectTimeout)
		if err != nil {
			logger.Fatal("invalid kubernetes.connect_timeout", zap.Error(err))
		}
		informerWatchdogInterval, err := time.ParseDuration(cfg.Kubernetes.InformerWatchdogInterval)
		if err != nil {
			logger.Fatal("invalid kubernetes.informer_watchdog_interval", zap.Error(err))
		}
		informerWatchdogStaleAfter, err := time.ParseDuration(cfg.Kubernetes.InformerWatchdogStaleAfter)
		if err != nil {
			logger.Fatal("invalid kubernetes.informer_watchdog_stale_after", zap.Error(err))
		}
		informerWatchdog = discovery.WatchdogOptions{
			Enabled:    cfg.Kubernetes.InformerWatchdogEnabled,
			Interval:   informerWatchdogInterval,
			StaleAfter: informerWatchdogStaleAfter,
		}

		k8sClient, k8sInitErr = kubernetesclient.New(context.Background(), kubernetesclient.Config{
			MaxRetryAttempts: cfg.Kubernetes.RetryMax,
			RetryDelay:       retryDelay,
			ConnectTimeout:   kubernetesConnectTimeout,
			MasterURL:        cfg.Kubernetes.MasterURL,
			KubeconfigPath:   cfg.Kubernetes.KubeconfigPath,
		})
		if k8sInitErr != nil {
			logger.Fatal("kubernetes client initialization failed", zap.Error(k8sInitErr))
		}

		namespaceDiscovery = discovery.NewNamespaceDiscovery(k8sClient.Clientset(), discovery.ListOptions{
			LabelKey:    discovery.DefaultEnvironmentNamespaceLabel,
			SyncTimeout: 10 * time.Second,
			Logger:      logger,
			Watchdog:    informerWatchdog,
		})
		if err := namespaceDiscovery.Start(ctx); err != nil {
			logger.Fatal("namespace discovery failed to start", zap.Error(err))
		}
		environments = namespaceDiscovery.List

		environmentLookup = func(name string) bool {
			for _, env := range namespaceDiscovery.List() {
				if env.Name == name {
					return true
				}
			}
			return false
		}

		serviceDiscovery = discovery.NewServiceDiscovery(k8sClient.Clientset(), discovery.ServiceListOptions{
			SyncTimeout:       10 * time.Second,
			EnvironmentLookup: environmentLookup,
			Logger:            logger,
			Watchdog:          informerWatchdog,
		})
		if err := serviceDiscovery.Start(ctx); err != nil {
			logger.Fatal("service discovery failed to start", zap.Error(err))
		}
		environmentServices = serviceDiscovery.ListByEnvironment

		adminUIDiscovery = discovery.NewAdminUIDiscovery(k8sClient.Clientset(), discovery.AdminUIDiscoveryOptions{
			SyncTimeout:       10 * time.Second,
			EnvironmentLookup: environmentLookup,
			Logger:            logger,
			Watchdog:          informerWatchdog,
		})
		if err := adminUIDiscovery.Start(ctx); err != nil {
			logger.Fatal("admin UI discovery failed to start", zap.Error(err))
		}
		adminUIByEnv = adminUIDiscovery.ListByEnvironment

		healthDiscovery = discovery.NewHealthDiscovery(k8sClient.Clientset(), discovery.HealthDiscoveryOptions{
			SyncTimeout:       10 * time.Second,
			EnvironmentLookup: environmentLookup,
			Logger:            logger,
		})
		if err := healthDiscovery.Start(ctx); err != nil {
			logger.Fatal("health discovery failed to start", zap.Error(err))
		}

		secretCacheTTL, err := time.ParseDuration(cfg.Secrets.CacheTTL)
		if err != nil {
			logger.Fatal("invalid secrets.cache_ttl", zap.Error(err))
		}
		secretsBroker = secretbroker.New(secretbroker.Options{
			Providers: []secretbroker.Provider{
				secretbroker.NewKubernetesProvider(k8sClient.Clientset()),
			},
			CacheTTL: secretCacheTTL,
			Logger:   logger,
		})
		logsViewer, err = logviewer.New(logviewer.Config{
			Kubernetes: k8sClient.Clientset(),
			Logger:     logger,
			Audit:      auditPipeline,
		})
		if err != nil {
			logger.Fatal("logs viewer initialization failed", zap.Error(err))
		}
	} else {
		environments = func() []environment.Environment {
			return []environment.Environment{}
		}
		environmentServices = func(string) []environment.Service {
			return []environment.Service{}
		}
		adminUIByEnv = func(string) []environment.AdminUI {
			return []environment.AdminUI{}
		}
	}

	if cfg.MySQL.Enabled {
		if strings.TrimSpace(cfg.MySQL.SecretNameTemplate) == "" && strings.TrimSpace(cfg.MySQL.SecretName) == "" {
			logger.Error("mysql_console is enabled but secret_name and secret_name_template are not configured")
		}
		if strings.TrimSpace(cfg.MySQL.SecretUserKey) == "" {
			logger.Error("mysql_console.secret_user_key is required")
		}
		if strings.TrimSpace(cfg.MySQL.SecretPasswordKey) == "" {
			logger.Error("mysql_console.secret_password_key is required")
		}
		if !cfg.Kubernetes.Enabled {
			logger.Warn("mysql console requires kubernetes discovery; disabled because kubernetes is off")
		} else {
			mysqlCfg := cfg.MySQL
			mysqlCfg.PodNamespace = strings.TrimSpace(mysqlCfg.PodNamespace)
			if strings.TrimSpace(mysqlCfg.PodNamespace) == "" {
				logger.Info("mysql console pod namespace not configured; defaulting to mysql service namespace during launch")
			}

			secretReadTimeout := kubernetesConnectTimeout
			if secretReadTimeout <= 0 {
				secretReadTimeout = 5 * time.Second
			}

			mysqlConsoleManager, err = mysqlconsole.New(mysqlconsole.Config{
				ConsoleConfig: mysqlCfg,
				ListServices:  environmentServices,
				GetSecret: func(namespace, name string) (*v1.Secret, error) {
					ctx, cancel := context.WithTimeout(context.Background(), secretReadTimeout)
					defer cancel()
					return k8sClient.Clientset().CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
				},
				SecretBroker: secretsBroker,
				SessionStore: sessionStore,
				Logger:       logger,
				Kubernetes:   k8sClient.Clientset(),
			})
			if err != nil {
				logger.Fatal("mysql console initialization failed", zap.Error(err))
			}
			mysqlConsoleManager.Start(ctx)
		}
	}

	if cfg.Mongo.Enabled {
		if !cfg.Kubernetes.Enabled {
			logger.Warn("mongo console requires kubernetes discovery; disabled because kubernetes is off")
		} else {
			podNamespace := strings.TrimSpace(cfg.Mongo.PodNamespace)
			if podNamespace == "" {
				podNamespace = strings.TrimSpace(os.Getenv("POD_NAMESPACE"))
			}
			mongoCfg := cfg.Mongo
			mongoCfg.PodNamespace = podNamespace

			secretReadTimeout := kubernetesConnectTimeout
			if secretReadTimeout <= 0 {
				secretReadTimeout = 5 * time.Second
			}

			mongoConsoleManager, err = mongoexpress.New(mongoexpress.Config{
				ConsoleConfig: mongoCfg,
				ListServices:  environmentServices,
				EnvironmentExists: func(name string) bool {
					if environmentLookup == nil {
						return true
					}
					return environmentLookup(name)
				},
				GetSecret: func(namespace, name string) (*v1.Secret, error) {
					ctx, cancel := context.WithTimeout(context.Background(), secretReadTimeout)
					defer cancel()
					return k8sClient.Clientset().CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
				},
				SecretBroker: secretsBroker,
				SessionStore: sessionStore,
				Kubernetes:   k8sClient.Clientset(),
				Logger:       logger,
			})
			if err != nil {
				logger.Fatal("mongo console initialization failed", zap.Error(err))
			}
			mongoConsoleManager.Start(ctx)
		}
	}

	if cfg.RabbitMQ.Enabled {
		if strings.TrimSpace(cfg.RabbitMQ.SecretName) == "" && strings.TrimSpace(cfg.RabbitMQ.SecretNameTemplate) == "" {
			logger.Error("rabbitmq_console is enabled but neither secret_name nor secret_name_template is configured; users may see RabbitMQ login form")
		}
		secretReadTimeout := kubernetesConnectTimeout
		if secretReadTimeout <= 0 {
			secretReadTimeout = 5 * time.Second
		}

		podNamespace := strings.TrimSpace(os.Getenv("POD_NAMESPACE"))

		var getSecretFn func(namespace, name string) (*v1.Secret, error)
		if cfg.Kubernetes.Enabled && k8sClient != nil {
			getSecretFn = func(namespace, name string) (*v1.Secret, error) {
				ctx, cancel := context.WithTimeout(context.Background(), secretReadTimeout)
				defer cancel()
				return k8sClient.Clientset().CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
			}
		}

		rabbitmqConsoleManager, err = rabbitmqconsole.New(rabbitmqconsole.Config{
			ConsoleConfig: cfg.RabbitMQ,
			ListServices:  environmentServices,
			GetSecret:     getSecretFn,
			SecretBroker:  secretsBroker,
			SessionStore:  sessionStore,
			PodNamespace:  podNamespace,
			Logger:        logger,
		})
		if err != nil {
			logger.Fatal("rabbitmq console initialization failed", zap.Error(err))
		}
	}

	if cfg.Redis.Enabled {
		if !cfg.Kubernetes.Enabled {
			logger.Warn("redis console requires kubernetes; disabled because kubernetes is off")
		} else {
			secretReadTimeout := kubernetesConnectTimeout
			if secretReadTimeout <= 0 {
				secretReadTimeout = 5 * time.Second
			}
			var getSecretFn func(namespace, name string) (*v1.Secret, error)
			if k8sClient != nil {
				getSecretFn = func(namespace, name string) (*v1.Secret, error) {
					ctx, cancel := context.WithTimeout(context.Background(), secretReadTimeout)
					defer cancel()
					return k8sClient.Clientset().CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
				}
			}
			redisConsoleManager, err = redisconsole.New(redisconsole.Config{
				ConsoleConfig: cfg.Redis,
				ListServices:  environmentServices,
				EnvironmentExists: func(name string) bool {
					if environmentLookup == nil {
						return true
					}
					return environmentLookup(name)
				},
				GetSecret:    getSecretFn,
				SecretBroker: secretsBroker,
				SessionStore: sessionStore,
				Kubernetes:   k8sClient.Clientset(),
				Logger:       logger,
			})
			if err != nil {
				logger.Fatal("redis console initialization failed", zap.Error(err))
			}
			redisConsoleManager.Start(ctx)
		}
	} else {
		logger.Warn("redis_console is disabled; redis UI will not be available")
	}

	if cfg.PostgreSQL.Enabled {
		if strings.TrimSpace(cfg.PostgreSQL.Image) == "" {
			logger.Error("postgresql_console.image is required")
		}
		if strings.TrimSpace(cfg.PostgreSQL.SecretName) == "" && strings.TrimSpace(cfg.PostgreSQL.SecretNameTemplate) == "" {
			logger.Error("postgresql_console is enabled but secret_name and secret_name_template are not configured")
		}
		if !cfg.Kubernetes.Enabled {
			logger.Warn("postgresql console requires kubernetes; disabled because kubernetes is off")
		} else {
			secretReadTimeout := kubernetesConnectTimeout
			if secretReadTimeout <= 0 {
				secretReadTimeout = 5 * time.Second
			}
			var getSecretFn func(namespace, name string) (*v1.Secret, error)
			if k8sClient != nil {
				getSecretFn = func(namespace, name string) (*v1.Secret, error) {
					ctx, cancel := context.WithTimeout(context.Background(), secretReadTimeout)
					defer cancel()
					return k8sClient.Clientset().CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
				}
			}
			pgConsoleManager, err = pgconsole.New(pgconsole.Config{
				ConsoleConfig: cfg.PostgreSQL,
				ListServices:  environmentServices,
				EnvironmentExists: func(name string) bool {
					if environmentLookup == nil {
						return true
					}
					return environmentLookup(name)
				},
				GetSecret:    getSecretFn,
				SecretBroker: secretsBroker,
				SessionStore: sessionStore,
				Kubernetes:   k8sClient.Clientset(),
				Logger:       logger,
			})
			if err != nil {
				logger.Fatal("postgresql console initialization failed", zap.Error(err))
			}
			pgConsoleManager.Start(ctx)
		}
	} else {
		logger.Warn("postgresql_console is disabled; postgresql UI will not be available")
	}

	if cfg.Memcached.Enabled {
		memcachedConsoleManager, err = memcachedconsole.New(memcachedconsole.Config{
			ConsoleConfig: cfg.Memcached,
			ListServices:  environmentServices,
			Logger:        logger,
		})
		if err != nil {
			logger.Fatal("memcached console initialization failed", zap.Error(err))
		}
	}

	proxyRequestTimeout, err := time.ParseDuration(cfg.Proxy.RequestTimeout)
	if err != nil {
		logger.Fatal("invalid proxy.request_timeout", zap.Error(err))
	}
	proxyDialTimeout, err := time.ParseDuration(cfg.Proxy.DialTimeout)
	if err != nil {
		logger.Fatal("invalid proxy.dial_timeout", zap.Error(err))
	}
	proxyResponseHeaderTimeout, err := time.ParseDuration(cfg.Proxy.ResponseHeaderTimeout)
	if err != nil {
		logger.Fatal("invalid proxy.response_header_timeout", zap.Error(err))
	}
	proxyIdleConnTimeout, err := time.ParseDuration(cfg.Proxy.IdleConnTimeout)
	if err != nil {
		logger.Fatal("invalid proxy.idle_conn_timeout", zap.Error(err))
	}
	proxyKeepAlive, err := time.ParseDuration(cfg.Proxy.KeepAlive)
	if err != nil {
		logger.Fatal("invalid proxy.keep_alive", zap.Error(err))
	}
	proxyRouteCacheTTL, err := time.ParseDuration(cfg.Proxy.RouteCacheTTL)
	if err != nil {
		logger.Fatal("invalid proxy.route_cache_ttl", zap.Error(err))
	}

	proxyRegistry := proxypkg.NewDiscoveryRegistry(environmentServices, proxypkg.UpstreamRegistryConfig{
		Scheme: "http",
		ListEnvironments: func() []environment.Environment {
			if environments == nil {
				return nil
			}
			return environments()
		},
		ListAdminUI: func(environmentName string) []environment.AdminUI {
			if adminUIByEnv == nil {
				return nil
			}
			return adminUIByEnv(environmentName)
		},
		ListAllAdminUI: func() []environment.AdminUI {
			if adminUIByEnv == nil || environments == nil {
				return nil
			}
			all := make([]environment.AdminUI, 0)
			for _, environment := range environments() {
				all = append(all, adminUIByEnv(environment.Name)...)
			}
			return all
		},
		ListAllServices: func() []environment.Service {
			if environmentServices == nil {
				return nil
			}
			all := make([]environment.Service, 0)
			for _, env := range environments() {
				all = append(all, environmentServices(env.Name)...)
			}
			return all
		},
		RefreshInterval: proxyRouteCacheTTL,
		Logger:          logger,
	})
	if err := proxyRegistry.Start(ctx, proxyRouteCacheTTL); err != nil {
		logger.Fatal("proxy discovery registry startup failed", zap.Error(err))
	}

	proxyEngine, err = proxypkg.NewHandler(proxypkg.EngineConfig{
		Enabled:                cfg.Proxy.Enabled,
		BasePath:               cfg.Proxy.BasePath,
		AdminRouteMode:         cfg.Proxy.AdminRouteMode,
		AdminRouteHost:         cfg.Proxy.AdminRouteHost,
		AdminToolsCookieDomain: cfg.Proxy.AdminToolsCookieDomain,
		RequestTimeout:         proxyRequestTimeout,
		DialTimeout:            proxyDialTimeout,
		ResponseHeaderTimeout:  proxyResponseHeaderTimeout,
		IdleConnTimeout:        proxyIdleConnTimeout,
		KeepAlive:              proxyKeepAlive,
		MaxIdleConns:           cfg.Proxy.MaxIdleConns,
		MaxConnsPerHost:        cfg.Proxy.MaxConnsPerHost,
		Registry:               proxyRegistry,
		Logger:                 logger,
		Audit:                  auditPipeline,
	})
	if err != nil {
		logger.Fatal("proxy initialization failed", zap.Error(err))
	}

	r := chi.NewRouter()
	securityMiddlewareConfig := securitypkg.MiddlewareConfig{
		Enabled:              cfg.Security.Enabled,
		TrustedOrigins:       cfg.Security.TrustedOrigins,
		RequireOrigin:        cfg.Security.RequireOrigin,
		BypassNoOrigin:       cfg.Security.BypassNoOrigin,
		MaxHeaderNameLength:  cfg.Security.MaxHeaderNameLength,
		MaxHeaderValueLength: cfg.Security.MaxHeaderValueLength,
		CSP:                  cfg.Security.CSP,
		FrameOptions:         cfg.Security.FrameOptions,
		ReferrerPolicy:       cfg.Security.ReferrerPolicy,
		PermissionsPolicy:    cfg.Security.PermissionsPolicy,
		ContentTypeNoSniff:   cfg.Security.ContentTypeNoSniff,
		HSTSSeconds:          cfg.Security.HSTSSeconds,
		RateLimit: securitypkg.RateLimitConfig{
			Enabled:           cfg.Security.RateLimit.Enabled,
			RequestsPerMinute: cfg.Security.RateLimit.RequestsPerMinute,
			Burst:             cfg.Security.RateLimit.Burst,
		},
	}
	r.Use(middleware.RealIP)
	r.Use(securitypkg.SecurityHeaders(securityMiddlewareConfig))
	r.Use(securitypkg.SanitizeHeaders(securityMiddlewareConfig, logger))
	r.Use(securitypkg.OriginValidation(securityMiddlewareConfig, logger))
	r.Use(securitypkg.RateLimit(securityMiddlewareConfig, logger))
	r.Use(logging.Middleware(logger))
	if authManager != nil {
		r.Use(authpkg.SessionMiddleware(authManager.SessionStore(), authpkg.SessionCookieName))
		r.Use(authpkg.UserMiddleware(authManager))
	}

	liveHealthHandler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":   "ok",
			"service":  cfg.App.Name,
			"env":      cfg.App.Environment,
			"instance": cfg.Instance,
		})
	}
	readyHealthHandler := func(w http.ResponseWriter, r *http.Request) {
		dependencies := []readinessInformerDependency{}
		if cfg.Kubernetes.Enabled {
			if namespaceDiscovery != nil {
				dependencies = append(dependencies, readinessInformerDependency{Name: "namespaces", Diagnostics: namespaceDiscovery.Diagnostics})
			}
			if serviceDiscovery != nil {
				dependencies = append(dependencies, readinessInformerDependency{Name: "services", Diagnostics: serviceDiscovery.Diagnostics})
			}
			if adminUIDiscovery != nil {
				dependencies = append(dependencies, readinessInformerDependency{Name: "adminui", Diagnostics: adminUIDiscovery.Diagnostics})
			}
		}
		statusCode, payload := readinessPayload(r.Context(), cfg, sessionStore, dependencies)
		w.Header().Set("Content-Type", "application/json")
		if statusCode == http.StatusServiceUnavailable {
			setRetryAfter(w)
		}
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(payload)
	}

	r.Get("/healthz/live", liveHealthHandler)
	r.Get("/healthz/ready", readyHealthHandler)
	r.Get("/health", readyHealthHandler)

	r.Get("/health/kubernetes", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		status := map[string]any{
			"available": false,
		}

		if !cfg.Kubernetes.Enabled {
			status["available"] = true
			status["status"] = "disabled"
			metrics.RecordHealthRequest("kubernetes", "disabled")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(status)
			return
		}

		health := k8sClient.HealthCheck(r.Context())
		status["available"] = health.Available
		status["serverVersion"] = health.ServerVersion
		status["checkDuration"] = health.CheckDuration
		status["checkedAt"] = health.CheckedAt
		if health.Error != "" {
			status["status"] = "unavailable"
			status["error"] = health.Error
			metrics.RecordHealthRequest("kubernetes", "failed")
			logger.Warn("kubernetes health check failed", zap.String("endpoint", "/health/kubernetes"), zap.String("error", health.Error))
			w.WriteHeader(http.StatusServiceUnavailable)
		} else {
			status["status"] = "ok"
			metrics.RecordHealthRequest("kubernetes", "success")
			w.WriteHeader(http.StatusOK)
		}

		_ = json.NewEncoder(w).Encode(status)
	})

	type diagnosticsRouteRegistry interface {
		ListRoutes() map[string]map[string][]environment.Service
		ListAdminUI() map[string][]environment.AdminUI
		LastRouteUpdateAt() time.Time
		LastSuccessfulRouteGenerationAt() time.Time
	}

	discoveryDiagnosticsHandler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		response := map[string]any{
			"kubernetes": map[string]any{
				"enabled":   cfg.Kubernetes.Enabled,
				"available": false,
				"status":    "disabled",
			},
			"namespaces": map[string]any{
				"count": 0,
			},
			"services": map[string]any{
				"count": 0,
				"byKind": map[string]int{
					string(environment.ServiceKindMySQL):    0,
					string(environment.ServiceKindMongoDB):  0,
					string(environment.ServiceKindRabbitMQ): 0,
					string(environment.ServiceKindRedis):    0,
					string(environment.ServiceKindPostgres): 0,
					string(environment.ServiceKindMemcache): 0,
				},
			},
			"adminUI": map[string]any{
				"count": 0,
			},
			"proxyRoutes": map[string]any{
				"active":               0,
				"generatedProxyRoutes": 0,
			},
			"informers":   map[string]any{},
			"generatedAt": time.Now().UTC(),
			"updatedAt":   time.Now().UTC(),
		}

		if cfg.Kubernetes.Enabled && k8sClient != nil {
			health := k8sClient.HealthCheck(r.Context())
			if health.Available {
				metrics.RecordHealthRequest("discovery_diagnostics", "success")
			} else {
				metrics.RecordHealthRequest("discovery_diagnostics", "failed")
				logger.Warn("discovery diagnostics health check failed", zap.String("error", health.Error))
			}
			response["kubernetes"] = map[string]any{
				"enabled":   true,
				"available": health.Available,
				"status": func() string {
					if health.Available {
						return "ok"
					}
					return "unavailable"
				}(),
				"serverVersion": health.ServerVersion,
				"checkDuration": health.CheckDuration,
				"checkedAt":     health.CheckedAt,
				"error":         health.Error,
			}
		}

		informers := map[string]any{}
		informerLag := map[string]any{
			"ageSeconds":       0,
			"status":           "unknown",
			"thresholdSeconds": informerWatchdog.StaleAfter.Seconds(),
		}
		informerDiagnostics := []discovery.InformerDiagnostics{}
		if namespaceDiscovery != nil {
			response["namespaces"] = map[string]any{
				"count": namespaceDiscovery.Count(),
			}
			namespaceDiagnostics := namespaceDiscovery.Diagnostics()
			informers["namespaces"] = namespaceDiagnostics
			informerDiagnostics = append(informerDiagnostics, namespaceDiagnostics)
			metrics.SetInformerLastEventAge("namespace", namespaceDiagnostics.LastEventAgeSeconds)
			metrics.SetInformerSynced("namespace", namespaceDiagnostics.Synced)
			response["lastNamespaceInformerSync"] = namespaceDiagnostics.LastSyncAt
			response["lastNamespaceEventAt"] = namespaceDiagnostics.LastEventAt
		}
		if serviceDiscovery != nil {
			serviceDiagnostics := serviceDiscovery.ServiceDiagnostics()
			response["services"] = map[string]any{
				"count":                           serviceDiscovery.Count(),
				"byKind":                          serviceDiscovery.CountTotalByKind(),
				"watchedNamespaces":               serviceDiagnostics.WatchedNamespaces,
				"environmentNamespaces":           serviceDiagnostics.EnvironmentNamespaces,
				"rawWatchedServices":              serviceDiagnostics.RawWatchedServices,
				"rawServiceEvents":                serviceDiagnostics.RawWatchedServices,
				"servicesInEnvironmentNamespaces": serviceDiagnostics.ServicesInEnvironmentNamespaces,
				"ignoredHeadlessServices":         serviceDiagnostics.IgnoredHeadlessServices,
				"ignoredNonEnvironmentServices":   serviceDiagnostics.IgnoredNonEnvironmentServices,
				"classifiedServices":              serviceDiagnostics.ClassifiedServices,
				"classifiedServiceKinds":          serviceDiagnostics.ClassifiedServiceKinds,
				"adminUiCandidates":               serviceDiagnostics.AdminUICandidates,
				"totalClassifierWarnings":         serviceDiagnostics.TotalClassifierWarnings,
				"lastClassifierWarnings":          serviceDiagnostics.LastClassifierWarnings,
			}
			informers["services"] = serviceDiagnostics.InformerDiagnostics
			informerDiagnostics = append(informerDiagnostics, serviceDiagnostics.InformerDiagnostics)
			metrics.SetInformerLastEventAge("service", serviceDiagnostics.LastEventAgeSeconds)
			metrics.SetInformerSynced("service", serviceDiagnostics.Synced)
			response["watchedNamespaces"] = serviceDiagnostics.WatchedNamespaces
			response["environmentNamespaces"] = serviceDiagnostics.EnvironmentNamespaces
			response["rawWatchedServices"] = serviceDiagnostics.RawWatchedServices
			response["rawServiceEvents"] = serviceDiagnostics.RawWatchedServices
			response["servicesInEnvironmentNamespaces"] = serviceDiagnostics.ServicesInEnvironmentNamespaces
			response["ignoredHeadlessServices"] = serviceDiagnostics.IgnoredHeadlessServices
			response["ignoredNonEnvironmentServices"] = serviceDiagnostics.IgnoredNonEnvironmentServices
			response["classifiedServiceKinds"] = serviceDiagnostics.ClassifiedServiceKinds
			response["adminUiCandidates"] = serviceDiagnostics.AdminUICandidates
			response["lastServiceInformerSync"] = serviceDiagnostics.LastSyncAt
			response["lastServiceEventAt"] = serviceDiagnostics.LastEventAt
			response["classifierWarnings"] = serviceDiagnostics.LastClassifierWarnings
		}
		if adminUIDiscovery != nil {
			adminUIDiagnostics := adminUIDiscovery.Diagnostics()
			response["adminUI"] = map[string]any{
				"count": adminUIDiscovery.Count(),
			}
			informers["adminUI"] = adminUIDiagnostics
			informerDiagnostics = append(informerDiagnostics, adminUIDiagnostics)
			metrics.SetInformerLastEventAge("adminui", adminUIDiagnostics.LastEventAgeSeconds)
			metrics.SetInformerSynced("adminui", adminUIDiagnostics.Synced)
		}
		response["informers"] = informers
		if len(informerDiagnostics) > 0 {
			informerLag = summarizeInformerLag(informerDiagnostics)
		}
		response["informerLag"] = informerLag

		registry, ok := interface{}(proxyRegistry).(diagnosticsRouteRegistry)
		if ok {
			activeRoutes := 0
			for _, routesByKind := range registry.ListRoutes() {
				for _, routes := range routesByKind {
					activeRoutes += len(routes)
				}
			}
			response["proxyRoutes"] = map[string]any{
				"active":                          activeRoutes,
				"generatedProxyRoutes":            activeRoutes,
				"lastProxyRouteCacheRefreshAt":    registry.LastRouteUpdateAt(),
				"lastProxyRouteUpdateAt":          registry.LastSuccessfulRouteGenerationAt(),
				"lastSuccessfulRouteGenerationAt": registry.LastSuccessfulRouteGenerationAt(),
			}
			response["generatedProxyRoutes"] = activeRoutes
			response["lastProxyRouteCacheRefreshAt"] = registry.LastRouteUpdateAt()
			response["lastProxyRouteUpdateAt"] = registry.LastSuccessfulRouteGenerationAt()
			response["lastSuccessfulRouteGenerationAt"] = registry.LastSuccessfulRouteGenerationAt()
		}

		if err := json.NewEncoder(w).Encode(response); err != nil {
			http.Error(w, `{"error":"failed to encode discovery diagnostics"}`, http.StatusInternalServerError)
		}
	}

	if authManager != nil {
		r.With(authManager.AuthRequired).Get("/api/discovery/diagnostics", discoveryDiagnosticsHandler)
	} else {
		r.Get("/api/discovery/diagnostics", discoveryDiagnosticsHandler)
	}

	operationalStatusHandler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")

		environmentTotal := 0
		activeRoutes := 0
		mysqlSessions := 0
		mongoSessions := 0
		mongoInstances := 0
		kubernetesStatus := map[string]any{
			"enabled":   cfg.Kubernetes.Enabled,
			"available": false,
			"status":    "disabled",
		}

		if namespaceDiscovery != nil {
			// Always report the number of logical environment groups, not raw
			// namespace count. When grouping is explicitly configured, use that
			// grouper; otherwise fall back to auto-grouping with the default "-"
			// separator so that dev-cms/dev-api/dev-frontend/dev-services all
			// count as a single "dev" environment.
			countGrouper := grouper
			if countGrouper == nil {
				countGrouper = environment.NewGrouper(environment.GroupingConfig{
					Enabled:   true,
					Separator: "-",
				})
			}
			environmentTotal = len(countGrouper.GroupEnvironments(namespaceDiscovery.List()))
		}
		if mysqlConsoleManager != nil {
			mysqlSessions = mysqlConsoleManager.ActiveSessionCount()
		}
		if mongoConsoleManager != nil {
			mongoSessions = mongoConsoleManager.ActiveSessionCount()
			mongoInstances = mongoConsoleManager.ActiveInstanceCount()
		}
		if cfg.Kubernetes.Enabled && k8sClient != nil {
			health := k8sClient.HealthCheck(r.Context())
			kubernetesStatus = map[string]any{
				"enabled":       true,
				"available":     health.Available,
				"status":        map[bool]string{true: "ok", false: "unavailable"}[health.Available],
				"serverVersion": health.ServerVersion,
				"checkedAt":     health.CheckedAt,
				"error":         health.Error,
			}
			if health.Available {
				metrics.RecordHealthRequest("operational_status", "success")
			} else {
				metrics.RecordHealthRequest("operational_status", "failed")
				logger.Warn("operational status health check failed", zap.String("error", health.Error))
			}
		} else {
			metrics.RecordHealthRequest("operational_status", "disabled")
		}

		if registry, ok := interface{}(proxyRegistry).(diagnosticsRouteRegistry); ok {
			for _, routesByKind := range registry.ListRoutes() {
				for _, routes := range routesByKind {
					activeRoutes += len(routes)
				}
			}
		}

		response := map[string]any{
			"kubernetes": kubernetesStatus,
			"environments": map[string]any{
				"count": environmentTotal,
			},
			"proxyRoutes": map[string]any{
				"active": activeRoutes,
			},
			"sessions": map[string]any{
				"active": mysqlSessions + mongoSessions,
				"mysql":  mysqlSessions,
				"mongo":  mongoSessions,
			},
			"websockets": map[string]any{
				"active": metrics.ActiveProxyWebsocketConnections(),
			},
			"auth": map[string]any{
				"enabled":  authManager != nil,
				"provider": map[bool]string{true: authpkg.DetectProvider(authManager.DefaultProvider()).Display, false: "disabled"}[authManager != nil],
				"status":   map[bool]string{true: "ok", false: "disabled"}[authManager != nil],
			},
			"mongo": map[string]any{
				"activeInstances": mongoInstances,
			},
			"updatedAt": time.Now().UTC(),
		}

		if err := json.NewEncoder(w).Encode(response); err != nil {
			http.Error(w, `{"error":"failed to encode operational status"}`, http.StatusInternalServerError)
		}
	}

	if authManager != nil {
		r.With(authManager.AuthRequired).Get("/api/operational/status", operationalStatusHandler)
	} else {
		r.Get("/api/operational/status", operationalStatusHandler)
	}

	realtimeSnapshot := func(r *http.Request) map[string]any {
		environmentNames := []string{}
		if namespaceDiscovery != nil {
			for _, env := range namespaceDiscovery.List() {
				environmentNames = append(environmentNames, env.Name)
			}
		}

		activeRoutes := 0
		if registry, ok := interface{}(proxyRegistry).(diagnosticsRouteRegistry); ok {
			for _, routesByKind := range registry.ListRoutes() {
				for _, routes := range routesByKind {
					activeRoutes += len(routes)
				}
			}
		}

		kubernetesAvailable := false
		kubernetesStatus := "disabled"
		kubernetesError := ""
		if cfg.Kubernetes.Enabled && k8sClient != nil {
			health := k8sClient.HealthCheck(r.Context())
			kubernetesAvailable = health.Available
			if health.Available {
				kubernetesStatus = "ok"
			} else {
				kubernetesStatus = "unavailable"
				kubernetesError = health.Error
			}
		}

		return map[string]any{
			"environments": map[string]any{
				"names": environmentNames,
				"count": len(environmentNames),
			},
			"proxyRoutes": map[string]any{
				"active": activeRoutes,
			},
			"kubernetes": map[string]any{
				"enabled":   cfg.Kubernetes.Enabled,
				"available": kubernetesAvailable,
				"status":    kubernetesStatus,
				"error":     kubernetesError,
			},
			"updatedAt": time.Now().UTC(),
		}
	}

	realtimeEventsHandler := func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, `{"error":"streaming unsupported"}`, http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		writeEvent := func(event string, payload map[string]any) {
			payload["event"] = event
			payload["emittedAt"] = time.Now().UTC()
			raw, err := json.Marshal(payload)
			if err != nil {
				logger.Warn("failed to marshal realtime event", zap.String("event", event), zap.Error(err))
				return
			}
			_, _ = fmt.Fprintf(w, "event: %s\n", event)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			flusher.Flush()
		}

		previous := realtimeSnapshot(r)
		writeEvent("snapshot", previous)

		heartbeat := time.NewTicker(5 * time.Second)
		keepalive := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		defer keepalive.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case <-keepalive.C:
				_, _ = fmt.Fprintf(w, ": keepalive\n\n")
				flusher.Flush()
			case <-heartbeat.C:
				current := realtimeSnapshot(r)
				writeEvent("heartbeat", current)

				prevEnv := previous["environments"].(map[string]any)
				nextEnv := current["environments"].(map[string]any)
				prevNames := stringSetFromAny(prevEnv["names"])
				nextNames := stringSetFromAny(nextEnv["names"])
				for name := range nextNames {
					if _, exists := prevNames[name]; !exists {
						writeEvent("environment.created", map[string]any{"environment": name})
					}
				}
				for name := range prevNames {
					if _, exists := nextNames[name]; !exists {
						writeEvent("environment.deleted", map[string]any{"environment": name})
					}
				}

				prevRoutes := previous["proxyRoutes"].(map[string]any)["active"]
				nextRoutes := current["proxyRoutes"].(map[string]any)["active"]
				if fmt.Sprint(prevRoutes) != fmt.Sprint(nextRoutes) {
					writeEvent("routes.updated", map[string]any{"active": nextRoutes})
				}

				prevKubernetes := previous["kubernetes"].(map[string]any)["status"]
				nextKubernetes := current["kubernetes"].(map[string]any)["status"]
				if fmt.Sprint(prevKubernetes) != fmt.Sprint(nextKubernetes) {
					writeEvent("kubernetes.status", current["kubernetes"].(map[string]any))
				}

				previous = current
			}
		}
	}

	if authManager != nil {
		r.With(authManager.AuthRequired).Get("/api/events", realtimeEventsHandler)
	} else {
		r.Get("/api/events", realtimeEventsHandler)
	}

	r.Get("/metrics", func(w http.ResponseWriter, r *http.Request) {
		promhttp.Handler().ServeHTTP(w, r)
	})

	updateRuntimeMetrics := func() {
		environmentTotal := 0
		serviceTotals := map[string]int{}
		mysqlSessions := 0
		mongoSessions := 0
		mongoInstances := 0

		if namespaceDiscovery != nil {
			// Always report logical group count, not raw namespace count.
			// See the same pattern in operationalStatusHandler above.
			countGrouper := grouper
			if countGrouper == nil {
				countGrouper = environment.NewGrouper(environment.GroupingConfig{
					Enabled:   true,
					Separator: "-",
				})
			}
			environmentTotal = len(countGrouper.GroupEnvironments(namespaceDiscovery.List()))
		}
		if serviceDiscovery != nil {
			serviceTotals = serviceDiscovery.CountTotalByKind()
		}
		if namespaceDiscovery != nil {
			namespaceDiagnostics := namespaceDiscovery.Diagnostics()
			metrics.SetInformerLastEventAge("namespace", namespaceDiagnostics.LastEventAgeSeconds)
			metrics.SetInformerSynced("namespace", namespaceDiagnostics.Synced)
		}
		if adminUIDiscovery != nil {
			adminUIDiagnostics := adminUIDiscovery.Diagnostics()
			metrics.SetInformerLastEventAge("adminui", adminUIDiagnostics.LastEventAgeSeconds)
			metrics.SetInformerSynced("adminui", adminUIDiagnostics.Synced)
		}
		if serviceDiscovery != nil {
			serviceDiagnostics := serviceDiscovery.Diagnostics()
			metrics.SetInformerLastEventAge("service", serviceDiagnostics.LastEventAgeSeconds)
			metrics.SetInformerSynced("service", serviceDiagnostics.Synced)
		}

		if mysqlConsoleManager != nil {
			mysqlSessions = mysqlConsoleManager.ActiveSessionCount()
		}
		if mongoConsoleManager != nil {
			mongoSessions = mongoConsoleManager.ActiveSessionCount()
			mongoInstances = mongoConsoleManager.ActiveInstanceCount()
		}

		metrics.SetDiscoveryCounts(environmentTotal, serviceTotals)
		metrics.SetActiveSessions(mysqlSessions, mongoSessions, mongoInstances)
	}
	updateRuntimeMetrics()
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				updateRuntimeMetrics()
			}
		}
	}()

	findEnvironmentByName := func(name string) (environment.Environment, bool) {
		if environments == nil {
			return environment.Environment{}, false
		}
		for _, env := range environments() {
			if env.Name == name {
				return env, true
			}
		}
		return environment.Environment{}, false
	}

	const (
		actionRead   = "read"
		actionLaunch = "launch"
	)

	filterAccessibleEnvironments := func(user *authpkg.User, source []environment.Environment) []environment.Environment {
		filtered := make([]environment.Environment, 0, len(source))
		if user == nil || authManager == nil {
			filtered = append(filtered, source...)
			return filtered
		}
		for _, env := range source {
			if authManager.CanReadEnvironment(user, env.Labels) {
				filtered = append(filtered, env)
			}
		}
		return filtered
	}

	toolForServiceKind := func(kind environment.ServiceKind) string {
		switch kind {
		case environment.ServiceKindMySQL:
			return "mysql"
		case environment.ServiceKindMongoDB:
			return "mongodb"
		case environment.ServiceKindRabbitMQ:
			return "rabbitmq"
		case environment.ServiceKindRedis:
			return "redis"
		case environment.ServiceKindAdminUI:
			return "admin-ui"
		default:
			return string(kind)
		}
	}

	filterAccessibleServices := func(user *authpkg.User, services []environment.Service) []environment.Service {
		if user == nil || authManager == nil {
			return services
		}
		filtered := make([]environment.Service, 0, len(services))
		for _, service := range services {
			if authManager.CanAccessTool(user, actionRead, toolForServiceKind(service.Kind)) {
				filtered = append(filtered, service)
			}
		}
		return filtered
	}

	auditUser := func(r *http.Request) *authpkg.User {
		if authManager == nil {
			return nil
		}
		user, _ := authManager.CurrentUser(r)
		return user
	}

	emitAccessAudit := func(r *http.Request, eventType audit.EventType, outcome audit.Outcome, envName, tool, action, reason string, status int) {
		if auditPipeline == nil {
			return
		}
		user := auditUser(r)
		event := audit.FromRequest(r, audit.Event{
			Type:        eventType,
			Outcome:     outcome,
			Environment: envName,
			Tool:        tool,
			Action:      action,
			Status:      status,
			Reason:      reason,
		})
		if user != nil {
			event.UserEmail = user.Email
			event.UserRole = user.Role
			event.Teams = user.Teams
		}
		auditPipeline.Emit(r.Context(), event)
	}

	r.Get("/api/environments", func(w http.ResponseWriter, r *http.Request) {
		requestLogger := logging.FromRequest(r, logger).Named("api")
		if !cfg.Kubernetes.Enabled {
			requestLogger.Debug("kubernetes disabled for environments endpoint")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]environment.Environment{})
			return
		}

		if environments == nil {
			requestLogger.Warn("environments endpoint requested before discovery initialization")
			http.Error(w, `{"error":"kubernetes discovery not initialized"}`, http.StatusServiceUnavailable)
			return
		}
		accessibleEnvironments := environments()
		if authManager != nil {
			user, ok := authManager.CurrentUser(r)
			if !ok {
				requestLogger.Warn("unauthorized access to environments endpoint")
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			accessibleEnvironments = filterAccessibleEnvironments(user, accessibleEnvironments)
			if len(accessibleEnvironments) == 0 {
				w.Header().Set("X-Admin-Gateway-Empty-Reason", "rbac_no_accessible_environments")
			}
		}
		requestLogger.Info("served environments",
			zap.Int("count", len(accessibleEnvironments)),
			zap.Bool("auth", authManager != nil))
		emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeSuccess, "", "environments", "list", "", http.StatusOK)

		w.Header().Set("Content-Type", "application/json")

		wantGroups := r.URL.Query().Get("group") == "true" || (r.URL.Query().Get("group") == "" && grouper != nil)
		if wantGroups && grouper != nil {
			groups := grouper.GroupEnvironments(accessibleEnvironments)
			if err := json.NewEncoder(w).Encode(groups); err != nil {
				requestLogger.Error("failed to encode grouped environments response", zap.Error(err))
				http.Error(w, `{"error":"failed to encode environments response"}`, http.StatusInternalServerError)
			}
			return
		}
		if err := json.NewEncoder(w).Encode(accessibleEnvironments); err != nil {
			requestLogger.Error("failed to encode environments response", zap.Error(err))
			http.Error(w, `{"error":"failed to encode environments response"}`, http.StatusInternalServerError)
		}
	})

	r.Get("/api/environments/{env}/services", func(w http.ResponseWriter, r *http.Request) {
		requestLogger := logging.FromRequest(r, logger).Named("api")
		if authManager != nil {
			envName := chi.URLParam(r, "env")
			env, ok := findEnvironmentByName(envName)
			if !ok {
				requestLogger.Warn("environment not found for services endpoint", zap.String("environment", envName))
				emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeFailure, envName, "services", "read", "environment_not_found", http.StatusNotFound)
				http.Error(w, `{"error":"environment not found"}`, http.StatusNotFound)
				return
			}

			user, userOK := authManager.CurrentUser(r)
			if !userOK {
				requestLogger.Warn("unauthorized access to services endpoint")
				emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeDenied, envName, "services", "read", "unauthorized", http.StatusUnauthorized)
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			if !authManager.CanReadEnvironment(user, env.Labels) {
				requestLogger.Warn("forbidden access to services endpoint", zap.String("email", user.Email), zap.String("environment", envName))
				emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, envName, "services", "read", "environment_policy_denied", http.StatusForbidden)
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return
			}
		}

		w.Header().Set("Content-Type", "application/json")
		envName := chi.URLParam(r, "env")
		services := environmentServices(envName)
		if authManager != nil {
			user, _ := authManager.CurrentUser(r)
			services = filterAccessibleServices(user, services)
		}
		emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeSuccess, envName, "services", "read", "", http.StatusOK)
		if err := json.NewEncoder(w).Encode(services); err != nil {
			requestLogger := logging.FromRequest(r, logger).Named("api")
			requestLogger.Error("failed to encode services response", zap.Error(err), zap.String("environment", envName))
			http.Error(w, `{"error":"failed to encode services response"}`, http.StatusInternalServerError)
		}
	})

	r.Get("/api/environments/{env}/admin-ui", func(w http.ResponseWriter, r *http.Request) {
		requestLogger := logging.FromRequest(r, logger).Named("api")
		if authManager != nil {
			envName := chi.URLParam(r, "env")
			env, ok := findEnvironmentByName(envName)
			if !ok {
				requestLogger.Warn("environment not found for admin UI endpoint", zap.String("environment", envName))
				emitAccessAudit(r, audit.EventAdminUIAccess, audit.OutcomeFailure, envName, "admin-ui", "read", "environment_not_found", http.StatusNotFound)
				http.Error(w, `{"error":"environment not found"}`, http.StatusNotFound)
				return
			}

			user, userOK := authManager.CurrentUser(r)
			if !userOK {
				requestLogger.Warn("unauthorized access to admin UI endpoint")
				emitAccessAudit(r, audit.EventAdminUIAccess, audit.OutcomeDenied, envName, "admin-ui", "read", "unauthorized", http.StatusUnauthorized)
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}

			if !authManager.CanReadEnvironment(user, env.Labels) {
				requestLogger.Warn("forbidden access to admin UI endpoint", zap.String("email", user.Email), zap.String("environment", envName))
				emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, envName, "admin-ui", "read", "environment_policy_denied", http.StatusForbidden)
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return
			}

			if !authManager.CanAccessTool(user, actionRead, "admin-ui") {
				requestLogger.Warn("forbidden admin UI tool access", zap.String("email", user.Email), zap.String("environment", envName))
				emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, envName, "admin-ui", "read", "tool_policy_denied", http.StatusForbidden)
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return
			}
		}

		w.Header().Set("Content-Type", "application/json")
		envName := chi.URLParam(r, "env")
		adminUIs := adminUIByEnv(envName)
		emitAccessAudit(r, audit.EventAdminUIAccess, audit.OutcomeSuccess, envName, "admin-ui", "read", "", http.StatusOK)
		if err := json.NewEncoder(w).Encode(adminUIs); err != nil {
			requestLogger.Error("failed to encode admin UI response", zap.Error(err), zap.String("environment", envName))
			http.Error(w, `{"error":"failed to encode admin UI response"}`, http.StatusInternalServerError)
		}
	})

	r.Route("/api/auth", func(r chi.Router) {
		if authManager == nil {
			r.Get("/providers", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"defaultProvider": "",
					"providers":       []any{},
				})
			})
			r.Get("/login", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/", http.StatusFound)
			})
			r.Get("/callback", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/", http.StatusFound)
			})
			r.Post("/logout", func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "/", http.StatusFound)
			})
			r.Get("/me", func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, `{"error":"authentication is disabled"}`, http.StatusNotImplemented)
			})
			r.Get("/csrf", func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, `{"error":"authentication is disabled"}`, http.StatusNotImplemented)
			})
			return
		}

		r.Use(authManager.CSRFMiddleware())
		r.Get("/providers", authManager.ProvidersHandler())
		r.Get("/login", authManager.LoginHandler())
		r.Get("/callback", authManager.CallbackHandler())
		r.Get("/csrf", authManager.CSRFTokenHandler())
		r.With(authManager.AuthRequired).Post("/logout", authManager.LogoutHandler())
		r.With(authManager.AuthRequired).Get("/me", authManager.MeHandler())
		r.With(authManager.AuthRequired).Get("/permissions", authManager.PermissionsHandler())
	})

	r.Get("/api/me", func(w http.ResponseWriter, r *http.Request) {
		if authManager == nil {
			http.Error(w, `{"authenticated":false}`, http.StatusNotImplemented)
			return
		}
		authManager.AuthRequired(authManager.MeHandler()).ServeHTTP(w, r)
	})
	r.Get("/api/me/permissions", func(w http.ResponseWriter, r *http.Request) {
		if authManager == nil {
			http.Error(w, `{"error":"authentication is disabled"}`, http.StatusNotImplemented)
			return
		}
		authManager.AuthRequired(authManager.PermissionsHandler()).ServeHTTP(w, r)
	})
	r.Get("/api/rbac/me", func(w http.ResponseWriter, r *http.Request) {
		if authManager == nil {
			http.Error(w, `{"error":"authentication is disabled"}`, http.StatusNotImplemented)
			return
		}
		authManager.AuthRequired(authManager.RBACMeHandler()).ServeHTTP(w, r)
	})

	type proxyRouteRegistry interface {
		ListRoutes() map[string]map[string][]environment.Service
	}

	registerProxyRoutes := func(router chi.Router, path string) {
		router.Get(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			registry, ok := interface{}(proxyRegistry).(proxyRouteRegistry)
			if !ok {
				http.Error(w, `{"error":"proxy route registry unavailable"}`, http.StatusServiceUnavailable)
				return
			}
			routes := registry.ListRoutes()

			if authManager != nil {
				user, ok := authManager.CurrentUser(r)
				if !ok {
					http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
					return
				}

				filtered := make(map[string]map[string][]environment.Service)
				for envName, toolServices := range routes {
					env, found := findEnvironmentByName(envName)
					if !found {
						continue
					}
					if !authManager.CanReadEnvironment(user, env.Labels) {
						continue
					}
					if _, ok := filtered[envName]; !ok {
						filtered[envName] = make(map[string][]environment.Service)
					}
					for tool, services := range toolServices {
						if !authManager.CanAccessTool(user, actionRead, tool) {
							continue
						}
						filtered[envName][tool] = services
					}
					if len(filtered[envName]) == 0 {
						delete(filtered, envName)
					}
				}
				routes = filtered
			}

			if err := json.NewEncoder(w).Encode(routes); err != nil {
				http.Error(w, `{"error":"failed to encode proxy routes"}`, http.StatusInternalServerError)
			}
		})
	}

	buildInventory := func(w http.ResponseWriter, r *http.Request) (inventorypkg.Builder, bool) {
		requestLogger := logging.FromRequest(r, logger).Named("api")
		if environments == nil || environmentServices == nil {
			requestLogger.Warn("inventory requested before discovery initialization")
			http.Error(w, `{"error":"kubernetes discovery not initialized"}`, http.StatusServiceUnavailable)
			return inventorypkg.Builder{}, false
		}

		accessibleEnvironments := environments()
		var user *authpkg.User
		if authManager != nil {
			currentUser, ok := authManager.CurrentUser(r)
			if !ok {
				requestLogger.Warn("unauthorized access to inventory endpoint")
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return inventorypkg.Builder{}, false
			}
			user = currentUser
			accessibleEnvironments = filterAccessibleEnvironments(user, accessibleEnvironments)
		}

		servicesByEnvironment := make(map[string][]environment.Service, len(accessibleEnvironments))
		for _, env := range accessibleEnvironments {
			servicesByEnvironment[env.Name] = environmentServices(env.Name)
		}

		routes := map[string]map[string][]environment.Service{}
		if registry, ok := interface{}(proxyRegistry).(proxyRouteRegistry); ok {
			routes = registry.ListRoutes()
		}

		return inventorypkg.Builder{
			Environments:          accessibleEnvironments,
			ServicesByEnvironment: servicesByEnvironment,
			Routes:                routes,
			CanUseTool: func(tool string) bool {
				if authManager == nil || user == nil {
					return true
				}
				return authManager.CanAccessTool(user, actionRead, tool)
			},
			CanLaunchTool: func(env environment.Environment, tool string) bool {
				if authManager == nil || user == nil {
					return true
				}
				return authManager.CanLaunchProxy(user, env.Labels, tool).Allowed
			},
		}, true
	}

	registerInventoryEndpoint := func(path string, build func(inventorypkg.Builder) any) {
		r.Get(path, func(w http.ResponseWriter, r *http.Request) {
			builder, ok := buildInventory(w, r)
			if !ok {
				return
			}

			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(build(builder)); err != nil {
				http.Error(w, `{"error":"failed to encode inventory response"}`, http.StatusInternalServerError)
			}
		})
	}

	registerInventoryEndpoint("/api/admin-uis", func(builder inventorypkg.Builder) any {
		return builder.AdminUIs()
	})
	registerInventoryEndpoint("/api/databases", func(builder inventorypkg.Builder) any {
		return builder.Databases()
	})
	registerInventoryEndpoint("/api/queues", func(builder inventorypkg.Builder) any {
		return builder.Queues()
	})
	registerInventoryEndpoint("/api/services", func(builder inventorypkg.Builder) any {
		return builder.Services()
	})

	canUseTool := func(w http.ResponseWriter, r *http.Request, environmentName, action string, tools ...string) (environment.Environment, bool) {
		if authManager == nil {
			return environment.Environment{}, true
		}
		isLogsReadRequest := action == actionRead && len(tools) == 1 && tools[0] == "logs"

		requestLogger := logging.FromRequest(r, logger).Named("api")
		user, ok := authManager.CurrentUser(r)
		if !ok {
			requestLogger.Warn("unauthorized tool access attempt", zap.String("environment", environmentName), zap.String("action", action))
			emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, environmentName, "", action, "unauthorized", http.StatusUnauthorized)
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return environment.Environment{}, false
		}
		if action != actionLaunch && !isLogsReadRequest && !authManager.CanAccessTool(user, action, tools...) {
			requestLogger.Warn("tool access forbidden", zap.String("environment", environmentName), zap.String("action", action), zap.String("email", user.Email))
			emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, environmentName, "", action, "tool_policy_denied", http.StatusForbidden)
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return environment.Environment{}, false
		}

		env, found := findEnvironmentByName(environmentName)
		if !found {
			requestLogger.Warn("environment not found for tool access", zap.String("environment", environmentName), zap.String("action", action))
			emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeFailure, environmentName, "", action, "environment_not_found", http.StatusNotFound)
			http.Error(w, `{"error":"environment not found"}`, http.StatusNotFound)
			return environment.Environment{}, false
		}
		if isLogsReadRequest {
			decision := authManager.CanAccessLogs(user, env.Labels)
			if !decision.Allowed {
				requestLogger.Warn("logs access forbidden",
					zap.String("environment", environmentName),
					zap.String("email", user.Email),
					zap.String("reason", decision.Reason),
					zap.String("requiredTeam", decision.RequiredTeam),
					zap.Strings("userTeams", decision.UserTeams),
				)
				emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, environmentName, "logs", action, "logs_policy_denied", http.StatusForbidden)
				writeForbiddenDecision(w, decision)
				return environment.Environment{}, false
			}
			return env, true
		}
		if !authManager.CanReadEnvironment(user, env.Labels) {
			requestLogger.Warn("tool access denied by environment policy",
				zap.String("environment", environmentName),
				zap.String("email", user.Email),
				zap.String("action", action),
			)
			emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, environmentName, "", action, "environment_policy_denied", http.StatusForbidden)
			http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
			return environment.Environment{}, false
		}

		if len(tools) > 0 {
			target, ok := adminConsoleToolFromPath(r.URL.Path, tools)
			if !ok {
				var parseErr error
				_, target, _, _, parseErr = proxypkg.ParsePath(
					r.URL.Path,
					strings.TrimRight(cfg.Proxy.BasePath, "/"),
					proxypkg.WithHost(r.Host),
					proxypkg.WithAdminRouteMode(cfg.Proxy.AdminRouteMode),
					proxypkg.WithAdminRouteHost(cfg.Proxy.AdminRouteHost),
				)
				if parseErr != nil {
					emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeFailure, environmentName, "", action, "proxy_path_invalid", http.StatusBadRequest)
					http.Error(w, `{"error":"invalid proxy path"}`, http.StatusBadRequest)
					return environment.Environment{}, false
				}
			}
			allowed := false
			for _, allowedTarget := range tools {
				if target == allowedTarget {
					allowed = true
					break
				}
			}
			if !allowed {
				requestLogger.Warn("invalid tool target requested", zap.String("environment", environmentName), zap.String("action", action), zap.String("tool", target))
				emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, environmentName, target, action, "tool_target_denied", http.StatusForbidden)
				http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
				return environment.Environment{}, false
			}
			if action == actionLaunch {
				decision := authManager.CanLaunchProxy(user, env.Labels, target)
				if !decision.Allowed {
					requestLogger.Warn("proxy launch forbidden",
						zap.String("environment", environmentName),
						zap.String("email", user.Email),
						zap.String("tool", target),
						zap.String("reason", decision.Reason),
						zap.String("requiredTeam", decision.RequiredTeam),
						zap.Strings("userTeams", decision.UserTeams),
					)
					emitAccessAudit(r, audit.EventRBACDenial, audit.OutcomeDenied, environmentName, target, action, "proxy_launch_denied", http.StatusForbidden)
					writeForbiddenDecision(w, decision)
					return environment.Environment{}, false
				}
			}
		}

		return env, true
	}

	proxyHandlerWithAuth := func(action string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			environmentName, target, _, _, parseErr := proxypkg.ParsePath(
				r.URL.Path,
				strings.TrimRight(cfg.Proxy.BasePath, "/"),
				proxypkg.WithHost(r.Host),
				proxypkg.WithAdminRouteMode(cfg.Proxy.AdminRouteMode),
				proxypkg.WithAdminRouteHost(cfg.Proxy.AdminRouteHost),
			)
			if parseErr != nil {
				http.Error(w, `{"error":"invalid proxy path"}`, http.StatusBadRequest)
				return
			}

			if _, ok := canUseTool(w, r, environmentName, action, target); !ok {
				return
			}
			proxyEngine.ServeHTTP(w, r)
		})
	}

	logsPodsHandler := func(w http.ResponseWriter, r *http.Request) {
		envName := chi.URLParam(r, "env")
		if logsViewer == nil {
			http.Error(w, `{"error":"logs viewer is unavailable"}`, http.StatusNotFound)
			return
		}
		if _, ok := canUseTool(w, r, envName, actionRead, "logs"); !ok {
			return
		}
		emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeSuccess, envName, "logs", "list_pods", "", http.StatusOK)
		logsViewer.ListPods(w, r, envName)
	}

	logsStreamHandler := func(w http.ResponseWriter, r *http.Request) {
		envName := chi.URLParam(r, "env")
		requestLogger := logging.FromRequest(r, logger).Named("logs")
		if logsViewer == nil {
			http.Error(w, `{"error":"logs viewer is unavailable"}`, http.StatusNotFound)
			return
		}
		if _, ok := canUseTool(w, r, envName, actionRead, "logs"); !ok {
			if authManager != nil {
				if _, authenticated := authManager.CurrentUser(r); !authenticated {
					requestLogger.Warn("logs websocket auth failure", zap.String("environment", envName))
				} else {
					requestLogger.Warn("logs websocket rbac forbidden", zap.String("environment", envName))
				}
			}
			return
		}
		emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeSuccess, envName, "logs", "stream", "", http.StatusSwitchingProtocols)
		logsViewer.Stream(w, r, envName)
	}

	logsStreamTimeoutBypass := func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		if isWebSocketUpgrade(r) {
			ctx = context.WithoutCancel(ctx)
		}
		logsStreamHandler(w, r.WithContext(ctx))
	}

	// Wrap logs routes with AuthRequired when auth is enabled so the session
	// context is populated before canUseTool / CanAccessLogs runs.  Without
	// this the WebSocket upgrade request arrives with an unauthenticated
	// context even though the browser sends a valid session cookie.
	if authManager != nil {
		r.With(authManager.AuthRequired).Get("/api/environments/{env}/logs/pods", logsPodsHandler)
		r.With(authManager.AuthRequired).Get("/api/environments/{env}/logs/stream", logsStreamTimeoutBypass)
	} else {
		r.Get("/api/environments/{env}/logs/pods", logsPodsHandler)
		r.Get("/api/environments/{env}/logs/stream", logsStreamTimeoutBypass)
	}

	r.Get("/api/environments/health", func(w http.ResponseWriter, r *http.Request) {
		if healthDiscovery == nil {
			writeHealthDiscoveryUnavailable(w)
			return
		}
		accessibleEnvironments := environments()
		if authManager != nil {
			user, ok := authManager.CurrentUser(r)
			if !ok {
				emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeDenied, "", "health", "list", "unauthorized", http.StatusUnauthorized)
				http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
				return
			}
			accessibleEnvironments = filterAccessibleEnvironments(user, accessibleEnvironments)
		}

		w.Header().Set("Content-Type", "application/json")
		emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeSuccess, "", "health", "list", "", http.StatusOK)
		if err := json.NewEncoder(w).Encode(healthDiscovery.ListHealth(accessibleEnvironments)); err != nil {
			http.Error(w, `{"error":"failed to encode health response"}`, http.StatusInternalServerError)
		}
	})

	r.Get("/api/environments/{env}/health", func(w http.ResponseWriter, r *http.Request) {
		envName := chi.URLParam(r, "env")
		if healthDiscovery == nil {
			writeHealthDiscoveryUnavailable(w)
			return
		}
		if _, ok := canUseTool(w, r, envName, actionRead); !ok {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		emitAccessAudit(r, audit.EventEnvironmentAccess, audit.OutcomeSuccess, envName, "health", "read", "", http.StatusOK)
		if err := json.NewEncoder(w).Encode(healthDiscovery.Health(envName)); err != nil {
			http.Error(w, `{"error":"failed to encode health response"}`, http.StatusInternalServerError)
		}
	})

	if authManager != nil {
		registerProxyRoutes(r.With(authManager.AuthRequired), "/api/proxy-routes")
		registerProxyRoutes(r.With(authManager.AuthRequired), "/api/proxy/routes")
		registerProxyRoutes(r.With(authManager.AuthRequired), "/proxy/routes")
	} else {
		registerProxyRoutes(r, "/api/proxy-routes")
		registerProxyRoutes(r, "/api/proxy/routes")
		registerProxyRoutes(r, "/proxy/routes")
	}

	{
		if cfg.RabbitMQ.Enabled && rabbitmqConsoleManager != nil {
			serveRabbitMQOAuthBootstrap := func(w http.ResponseWriter, req *http.Request) {
				rabbitmqconsole.ServeOAuthBootstrapStub(w)
			}
			serveRabbitMQOAuthFallback := func(w http.ResponseWriter, req *http.Request) {
				rabbitmqconsole.ServeOAuthFallbackStub(w)
			}
			serveRabbitMQGatewayPrefix := func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				rabbitmqconsole.ServeGatewayPrefixScript(w, "/rabbitmq/"+environmentName)
			}
			rejectRabbitMQStaticRetry := func(w http.ResponseWriter, req *http.Request) {
				http.NotFound(w, req)
			}

			r.Get("/rabbitmq/{environment}/js/oidc-oauth/bootstrap.js", serveRabbitMQOAuthBootstrap)
			r.Get("/rabbitmq/{environment}/js/oidc-oauth/oauth-fallback.js", serveRabbitMQOAuthFallback)
			r.Get("/rabbitmq/{environment}/js/gateway-prefix.js", serveRabbitMQGatewayPrefix)
			r.Get("/rabbitmq/{environment}/proxy/rabbitmq/{targetEnvironment}/js/oidc-oauth/bootstrap.js", rejectRabbitMQStaticRetry)
			r.Get("/proxy/rabbitmq/{environment}/js/oidc-oauth/bootstrap.js", rejectRabbitMQStaticRetry)

			legacyRabbitMQProxyRoute := func(router chi.Router) {
				redirectToCanonical := func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					legacyPrefix := "/proxy/rabbitmq/" + environmentName
					canonicalPrefix := "/rabbitmq/" + environmentName
					suffix := strings.TrimPrefix(req.URL.Path, legacyPrefix)
					if suffix == "" {
						suffix = "/"
					}
					if isRabbitMQStaticProxySuffix(suffix) {
						http.NotFound(w, req)
						return
					}
					if _, ok := canUseTool(w, req, environmentName, actionRead, "rabbitmq"); !ok {
						return
					}
					redirectURL := *req.URL
					redirectURL.Path = canonicalPrefix + suffix
					redirectURL.RawPath = ""
					http.Redirect(w, req, redirectURL.String(), http.StatusFound)
				}

				router.Get("/", redirectToCanonical)
				router.Get("/*", redirectToCanonical)
			}
			if authManager != nil {
				r.Route("/proxy/rabbitmq/{environment}", func(router chi.Router) {
					router.Use(authManager.AuthRequired)
					legacyRabbitMQProxyRoute(router)
				})
			} else {
				r.Route("/proxy/rabbitmq/{environment}", legacyRabbitMQProxyRoute)
			}
		}

		proxyRoots := map[string]struct{}{
			strings.TrimRight(cfg.Proxy.BasePath, "/"): {},
			"/proxy": {},
		}
		if cfg.Proxy.Enabled {
			for proxyRoot := range proxyRoots {
				if proxyRoot == "" {
					proxyRoot = "/api/proxy"
				}

				if authManager != nil {
					r.With(authManager.AuthRequired).Handle(proxyRoot, proxyHandlerWithAuth(actionLaunch))
					r.With(authManager.AuthRequired).Handle(proxyRoot+"/*", proxyHandlerWithAuth(actionLaunch))
				} else {
					r.Handle(proxyRoot, proxyEngine)
					r.Handle(proxyRoot+"/*", proxyEngine)
				}
			}
		}

		for _, adminRoot := range []string{"/admin-ui", "/app/admin"} {
			if authManager != nil {
				r.With(authManager.AuthRequired).Handle(adminRoot, proxyHandlerWithAuth(actionLaunch))
				r.With(authManager.AuthRequired).Handle(adminRoot+"/*", proxyHandlerWithAuth(actionLaunch))
			} else {
				r.Handle(adminRoot, proxyEngine)
				r.Handle(adminRoot+"/*", proxyEngine)
			}
		}

		if cfg.RabbitMQ.Enabled && rabbitmqConsoleManager != nil {
			// RabbitMQ management proxy with injected Basic Auth credentials.
			rabbitmqProxyRoute := func(router chi.Router) {
				router.Get("/", func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					if _, ok := canUseTool(w, req, environmentName, actionRead, "rabbitmq"); !ok {
						return
					}
					rabbitmqConsoleManager.ProxyHandler(w, req, environmentName)
				})
				router.Get("/*", func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					if _, ok := canUseTool(w, req, environmentName, actionRead, "rabbitmq"); !ok {
						return
					}
					rabbitmqConsoleManager.ProxyHandler(w, req, environmentName)
				})
			}
			if authManager != nil {
				r.Route("/rabbitmq/{environment}", func(router chi.Router) {
					router.Use(authManager.AuthRequired)
					rabbitmqProxyRoute(router)
				})
			} else {
				r.Route("/rabbitmq/{environment}", rabbitmqProxyRoute)
			}
		} else if authManager != nil {
			r.With(authManager.AuthRequired).Handle("/rabbitmq", proxyHandlerWithAuth(actionLaunch))
			r.With(authManager.AuthRequired).Handle("/rabbitmq/*", proxyHandlerWithAuth(actionLaunch))
		} else {
			r.Handle("/rabbitmq", proxyEngine)
			r.Handle("/rabbitmq/*", proxyEngine)
		}
	}

	if cfg.MySQL.Enabled && mysqlConsoleManager != nil {
		mysqlRoutes := func(router chi.Router) {
			mysqlProxy := func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionRead, "mysql"); !ok {
					return
				}
				mysqlConsoleManager.ProxyHandler(w, req, environmentName)
			}

			router.Post("/launch", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionLaunch, "mysql"); !ok {
					return
				}
				mysqlConsoleManager.CreateLaunchHandler(w, req, environmentName)
			})
			router.HandleFunc("/proxy", mysqlProxy)
			router.HandleFunc("/proxy/*", mysqlProxy)
		}

		if authManager != nil {
			r.Route("/api/admin/mysql/console/{environment}", func(router chi.Router) {
				router.Use(authManager.AuthRequired)
				mysqlRoutes(router)
			})
		} else {
			r.Route("/api/admin/mysql/console/{environment}", mysqlRoutes)
		}
	}

	if cfg.Mongo.Enabled && mongoConsoleManager != nil {
		mongoRoutes := func(router chi.Router) {
			router.Post("/launch", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionLaunch, "mongodb"); !ok {
					return
				}
				mongoConsoleManager.CreateLaunchHandler(w, req, environmentName)
			})
			router.HandleFunc("/proxy", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionRead, "mongodb"); !ok {
					return
				}
				mongoConsoleManager.ProxyHandler(w, req, environmentName)
			})
			router.HandleFunc("/proxy/*", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionRead, "mongodb"); !ok {
					return
				}
				mongoConsoleManager.ProxyHandler(w, req, environmentName)
			})
		}

		if authManager != nil {
			r.Route("/api/admin/mongodb/console/{environment}", func(router chi.Router) {
				router.Use(authManager.AuthRequired)
				mongoRoutes(router)
			})
		} else {
			r.Route("/api/admin/mongodb/console/{environment}", mongoRoutes)
		}
	}

	if cfg.RabbitMQ.Enabled && rabbitmqConsoleManager != nil {
		rabbitmqConsoleRoutes := func(router chi.Router) {
			router.Post("/launch", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionLaunch, "rabbitmq"); !ok {
					return
				}
				rabbitmqConsoleManager.CreateLaunchHandler(w, req, environmentName)
			})
		}

		if authManager != nil {
			r.Route("/api/admin/rabbitmq/console/{environment}", func(router chi.Router) {
				router.Use(authManager.AuthRequired)
				rabbitmqConsoleRoutes(router)
			})
		} else {
			r.Route("/api/admin/rabbitmq/console/{environment}", rabbitmqConsoleRoutes)
		}
	}

	if cfg.Redis.Enabled && redisConsoleManager != nil {
		redisRoutes := func(router chi.Router) {
			redisProxy := func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionRead, "redis"); !ok {
					return
				}
				redisConsoleManager.ProxyHandler(w, req, environmentName)
			}
			router.Post("/launch", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionLaunch, "redis"); !ok {
					return
				}
				redisConsoleManager.CreateLaunchHandler(w, req, environmentName)
			})
			router.HandleFunc("/proxy", redisProxy)
			router.HandleFunc("/proxy/*", redisProxy)
		}
		if authManager != nil {
			r.Route("/api/admin/redis/console/{environment}", func(router chi.Router) {
				router.Use(authManager.AuthRequired)
				redisRoutes(router)
			})
		} else {
			r.Route("/api/admin/redis/console/{environment}", redisRoutes)
		}
	}

	if cfg.PostgreSQL.Enabled && pgConsoleManager != nil {
		if authManager != nil {
			r.Route("/proxy/postgresql/{environment}", func(router chi.Router) {
				router.Use(authManager.AuthRequired)
				router.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					if _, ok := canUseTool(w, req, environmentName, actionRead, "postgresql"); !ok {
						return
					}
					pgConsoleManager.ProxyHandler(w, req, environmentName)
				})
				router.HandleFunc("/*", func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					if _, ok := canUseTool(w, req, environmentName, actionRead, "postgresql"); !ok {
						return
					}
					pgConsoleManager.ProxyHandler(w, req, environmentName)
				})
			})
		} else {
			r.Route("/proxy/postgresql/{environment}", func(router chi.Router) {
				router.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					pgConsoleManager.ProxyHandler(w, req, environmentName)
				})
				router.HandleFunc("/*", func(w http.ResponseWriter, req *http.Request) {
					environmentName := chi.URLParam(req, "environment")
					pgConsoleManager.ProxyHandler(w, req, environmentName)
				})
			})
		}

		pgRoutes := func(router chi.Router) {
			router.Post("/launch", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionLaunch, "postgresql"); !ok {
					return
				}
				pgConsoleManager.CreateLaunchHandler(w, req, environmentName)
			})
			router.HandleFunc("/proxy", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionRead, "postgresql"); !ok {
					return
				}
				pgConsoleManager.ProxyHandler(w, req, environmentName)
			})
			router.HandleFunc("/proxy/*", func(w http.ResponseWriter, req *http.Request) {
				environmentName := chi.URLParam(req, "environment")
				if _, ok := canUseTool(w, req, environmentName, actionRead, "postgresql"); !ok {
					return
				}
				pgConsoleManager.ProxyHandler(w, req, environmentName)
			})
		}
		if authManager != nil {
			r.Route("/api/admin/postgresql/console/{environment}", func(router chi.Router) {
				router.Use(authManager.AuthRequired)
				pgRoutes(router)
			})
		} else {
			r.Route("/api/admin/postgresql/console/{environment}", pgRoutes)
		}
	}

	if cfg.Memcached.Enabled && memcachedConsoleManager != nil {
		memcachedStatsRoute := func(w http.ResponseWriter, req *http.Request) {
			environmentName := chi.URLParam(req, "environment")
			if _, ok := canUseTool(w, req, environmentName, actionRead, "memcached"); !ok {
				return
			}
			memcachedConsoleManager.StatsHandler(w, req, environmentName)
		}
		if authManager != nil {
			r.With(authManager.AuthRequired).Get("/api/admin/memcached/{environment}/stats", memcachedStatsRoute)
		} else {
			r.Get("/api/admin/memcached/{environment}/stats", memcachedStatsRoute)
		}
	}

	hs := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- hs.ListenAndServe()
	}()

	logger.Info("gateway started", zap.String("addr", cfg.Addr()), zap.String("env", cfg.App.Environment))

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		logger.Info("shutdown initiated")
		if err := hs.Shutdown(shutdownCtx); err != nil {
			logger.Fatal("server shutdown error", zap.Error(err))
		}
		logger.Info("shutdown complete")
	case err := <-errCh:
		if err != nil && err != http.ErrServerClosed {
			logger.Fatal("server failed", zap.Error(err))
		}
	}

	return nil
}

func stringSetFromAny(value any) map[string]struct{} {
	out := map[string]struct{}{}
	items, ok := value.([]string)
	if ok {
		for _, item := range items {
			out[item] = struct{}{}
		}
		return out
	}

	genericItems, ok := value.([]any)
	if !ok {
		return out
	}
	for _, item := range genericItems {
		if text, ok := item.(string); ok {
			out[text] = struct{}{}
		}
	}
	return out
}

func envBoolDefault(name string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return value
}

func summarizeInformerLag(informers []discovery.InformerDiagnostics) map[string]any {
	maxAge := 0.0
	threshold := 0.0
	status := "ok"
	for _, informer := range informers {
		if informer.LastEventAgeSeconds > maxAge {
			maxAge = informer.LastEventAgeSeconds
		}
		if threshold <= 0 && informer.StaleThresholdSeconds > 0 {
			threshold = informer.StaleThresholdSeconds
		}
		status = worstInformerStatus(status, informer.Status)
	}
	return map[string]any{
		"ageSeconds":       maxAge,
		"status":           status,
		"thresholdSeconds": threshold,
	}
}

func worstInformerStatus(current, next string) string {
	rank := map[string]int{
		"ok":       0,
		"unknown":  1,
		"stale":    2,
		"unsynced": 3,
		"expired":  3,
	}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

type readinessInformerDependency struct {
	Name        string
	Diagnostics func() discovery.InformerDiagnostics
}

const healthRetryAfterSeconds = "10"

func setRetryAfter(w http.ResponseWriter) {
	w.Header().Set("Retry-After", healthRetryAfterSeconds)
}

func writeHealthDiscoveryUnavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	setRetryAfter(w)
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": "health discovery is unavailable",
		"hint":  "retry after cache sync completes",
	})
}

func readinessPayload(ctx context.Context, cfg *config.Config, store sessionstore.Store, informers []readinessInformerDependency) (int, map[string]any) {
	ready := true
	checks := map[string]any{}

	informerChecks := map[string]any{}
	for _, informer := range informers {
		if informer.Name == "" || informer.Diagnostics == nil {
			continue
		}
		diagnostics := informer.Diagnostics()
		status := "ok"
		if !diagnostics.Synced {
			status = "unsynced"
			ready = false
		}
		informerChecks[informer.Name] = map[string]any{
			"status":                 status,
			"synced":                 diagnostics.Synced,
			"lastSyncAt":             diagnostics.LastSyncAt,
			"lastEventAt":            diagnostics.LastEventAt,
			"lastEventAgeSeconds":    diagnostics.LastEventAgeSeconds,
			"staleThresholdSeconds":  diagnostics.StaleThresholdSeconds,
			"watchdogRestartCount":   diagnostics.WatchdogRestartCount,
			"watchdogLastRestartAt":  diagnostics.WatchdogLastRestartAt,
			"watchdogLastRestartWhy": diagnostics.WatchdogLastRestartReason,
		}
	}
	checks["informers"] = informerChecks

	sessionStatus := "disabled"
	sessionBackend := ""
	if cfg != nil {
		sessionBackend = strings.ToLower(strings.TrimSpace(cfg.Session.Backend))
	}
	if sessionBackend == "redis" {
		sessionStatus = "ok"
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if store == nil {
			sessionStatus = "unavailable"
			ready = false
		} else if err := store.Ping(pingCtx); err != nil {
			sessionStatus = "unavailable"
			ready = false
			checks["sessionError"] = err.Error()
		}
	}
	checks["sessionStore"] = map[string]any{
		"backend": sessionBackend,
		"status":  sessionStatus,
	}

	statusCode := http.StatusOK
	status := "ready"
	if !ready {
		statusCode = http.StatusServiceUnavailable
		status = "unready"
	}
	return statusCode, map[string]any{
		"status": status,
		"checks": checks,
	}
}

func writeForbiddenDecision(w http.ResponseWriter, decision authpkg.AccessDecision) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":        "forbidden",
		"reason":       decision.Reason,
		"requiredTeam": decision.RequiredTeam,
		"userTeams":    decision.UserTeams,
		"userRole":     decision.UserRole,
	})
}

func adminConsoleToolFromPath(rawPath string, allowedTools []string) (string, bool) {
	trimmed := strings.Trim(strings.TrimSpace(rawPath), "/")
	if trimmed == "" {
		return "", false
	}
	parts := strings.Split(trimmed, "/")
	if len(parts) < 5 || parts[0] != "api" || parts[1] != "admin" || parts[3] != "console" {
		return "", false
	}
	tool := strings.ToLower(strings.TrimSpace(parts[2]))
	for _, allowedTool := range allowedTools {
		if tool == strings.ToLower(strings.TrimSpace(allowedTool)) {
			return tool, true
		}
	}
	return "", false
}

func isRabbitMQStaticProxySuffix(suffix string) bool {
	suffix = strings.TrimLeft(strings.TrimSpace(suffix), "/")
	return strings.HasPrefix(suffix, "js/") ||
		strings.HasPrefix(suffix, "css/") ||
		strings.HasPrefix(suffix, "img/") ||
		strings.HasPrefix(suffix, "assets/") ||
		suffix == "favicon.ico"
}

func isWebSocketUpgrade(r *http.Request) bool {
	connection := strings.ToLower(r.Header.Get("Connection"))
	upgrade := strings.ToLower(r.Header.Get("Upgrade"))
	return strings.Contains(connection, "upgrade") && upgrade == "websocket"
}

func newAuditPipeline(cfg *config.Config, logger *zap.Logger) (*audit.Pipeline, error) {
	sinks := []audit.Sink{audit.NewLogSink(logger)}
	endpoint := strings.TrimSpace(cfg.Audit.HTTPEndpoint)
	if endpoint != "" {
		timeout, err := time.ParseDuration(cfg.Audit.HTTPTimeout)
		if err != nil {
			return nil, err
		}
		httpSink, err := audit.NewHTTPSink("http", endpoint, cfg.Audit.HTTPHeaders, timeout)
		if err != nil {
			return nil, err
		}
		sinks = append(sinks, httpSink)
	}
	return audit.NewPipeline(logger, audit.Config{
		Enabled:    cfg.Audit.Enabled,
		BufferSize: cfg.Audit.BufferSize,
	}, sinks...), nil
}
