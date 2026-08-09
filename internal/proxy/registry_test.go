package proxy

import (
	"errors"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
)

func TestDiscoveryRegistryResolveByKind(t *testing.T) {
	reg := NewDiscoveryRegistry(func(environmentName string) []environment.Service {
		if environmentName != "dev" {
			return nil
		}
		return []environment.Service{
			{
				Name:        "rabbitmq",
				Kind:        environment.ServiceKindRabbitMQ,
				Environment: "dev",
				ClusterIP:   "10.0.0.11",
				Namespace:   "dev",
				Labels:      map[string]string{"app.kubernetes.io/name": "rabbitmq"},
				Ports: []environment.ServicePort{
					{Name: "db", Protocol: "TCP", Port: 5672},
					{Name: "http-stats", Protocol: "TCP", Port: 15672},
				},
			},
		}
	}, UpstreamRegistryConfig{})

	upstream, err := reg.Resolve("dev", "rabbitmq", 0)
	if err != nil {
		t.Fatalf("expected upstream, got error: %v", err)
	}
	if upstream.URL == nil {
		t.Fatalf("expected upstream URL")
	}
	if got := upstream.Port; got != 15672 {
		t.Fatalf("expected preferred management port 15672, got %d", got)
	}
	if upstream.URL.Host != "rabbitmq.dev.svc.cluster.local:15672" {
		t.Fatalf("unexpected upstream host: %s", upstream.URL.Host)
	}
}

func TestDiscoveryRegistryIgnoresHeadlessServicesForRoutes(t *testing.T) {
	reg := NewDiscoveryRegistry(func(environmentName string) []environment.Service {
		if environmentName != "dev" {
			return nil
		}
		return []environment.Service{
			{
				Name:        "rabbitmq",
				Kind:        environment.ServiceKindRabbitMQ,
				Environment: "dev",
				ClusterIP:   "None",
				Namespace:   "dev",
				Ports: []environment.ServicePort{
					{Name: "mgmt", Protocol: "TCP", Port: 15672},
				},
			},
		}
	}, UpstreamRegistryConfig{})

	if _, err := reg.Resolve("dev", "rabbitmq", 0); !errors.Is(err, ErrNoServicesAvailable) {
		t.Fatalf("expected headless service to be ignored for routing, got %v", err)
	}

	routes := reg.ListRoutes()
	if len(routes) != 0 {
		t.Fatalf("expected no routes for headless service, got %#v", routes)
	}
}

func TestDiscoveryRegistryResolveWithoutNamespaceStillUsesClusterIP(t *testing.T) {
	reg := NewDiscoveryRegistry(func(environmentName string) []environment.Service {
		if environmentName != "dev" {
			return nil
		}
		return []environment.Service{
			{
				Name:        "rabbitmq",
				Kind:        environment.ServiceKindRabbitMQ,
				Environment: "dev",
				ClusterIP:   "10.0.0.22",
				Labels:      map[string]string{"app.kubernetes.io/name": "rabbitmq"},
				Ports: []environment.ServicePort{
					{Name: "http-stats", Protocol: "TCP", Port: 15672},
				},
			},
		}
	}, UpstreamRegistryConfig{})

	upstream, err := reg.Resolve("dev", "rabbitmq", 0)
	if err != nil {
		t.Fatalf("expected upstream, got error: %v", err)
	}
	if upstream.URL == nil {
		t.Fatalf("expected upstream URL")
	}
	if upstream.URL.Host != "10.0.0.22:15672" {
		t.Fatalf("expected cluster IP host, got %s", upstream.URL.Host)
	}
}

func TestDynamicRouteRegistryRefreshFromAllServices(t *testing.T) {
	services := []environment.Service{
		{
			Name:        "phpmyadmin",
			Kind:        environment.ServiceKindMySQL,
			Environment: "kan-1733",
			Namespace:   "kan-1733",
			ClusterIP:   "10.1.1.11",
			Labels:      map[string]string{"app.kubernetes.io/name": "phpmyadmin"},
			Ports:       []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}, {Name: "https", Protocol: "TCP", Port: 443}},
		},
		{
			Name:        "rabbitmq",
			Kind:        environment.ServiceKindRabbitMQ,
			Environment: "kan-1733",
			Namespace:   "kan-1733",
			ClusterIP:   "10.1.1.12",
			Labels:      map[string]string{"app.kubernetes.io/name": "rabbitmq"},
			Ports:       []environment.ServicePort{{Name: "amqp", Protocol: "TCP", Port: 5672}, {Name: "http-stats", Protocol: "TCP", Port: 15672}},
		},
	}

	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return services
		},
		RefreshInterval: 0,
	})

	upstream, err := reg.Resolve("kan-1733", "mysql", 0)
	if err != nil {
		t.Fatalf("expected upstream, got %v", err)
	}
	if upstream.ServiceKind != environment.ServiceKindMySQL {
		t.Fatalf("expected mysql service, got %s", upstream.ServiceKind)
	}
	if upstream.ServiceName != "phpmyadmin" || upstream.Port != 80 || upstream.URL.Scheme != "http" {
		t.Fatalf("expected phpmyadmin:80 over http, got service=%s port=%d url=%s", upstream.ServiceName, upstream.Port, upstream.URL.String())
	}

	routes := reg.ListRoutes()
	if got := len(routes["kan-1733"][string(environment.ServiceKindMySQL)]); got != 1 {
		t.Fatalf("expected 1 mysql route entry, got %d", got)
	}
}

func TestDiscoveryRegistryCreatesHTTPAdminAndDiscoveredConsoleRoutes(t *testing.T) {
	services := []environment.Service{
		routeService("phpmyadmin", environment.ServiceKindMySQL, "dev-cms", "10.1.1.10", map[string]string{"app.kubernetes.io/name": "phpmyadmin"}, []environment.ServicePort{
			{Name: "http", Protocol: "TCP", Port: 80},
			{Name: "https", Protocol: "TCP", Port: 443},
		}),
		routeService("mongo-express", environment.ServiceKindMongoDB, "dev-cms", "10.1.1.11", map[string]string{"app": "mongo-express"}, []environment.ServicePort{
			{Name: "http", Protocol: "TCP", Port: 8081},
		}),
		routeService("rabbitmq", environment.ServiceKindRabbitMQ, "dev-cms", "10.1.1.12", map[string]string{"app.kubernetes.io/name": "rabbitmq"}, []environment.ServicePort{
			{Name: "amqp", Protocol: "TCP", Port: 5672},
			{Name: "http-stats", Protocol: "TCP", Port: 15672},
		}),
		routeService("mysql", environment.ServiceKindMySQL, "dev-cms", "10.1.1.13", map[string]string{"app.kubernetes.io/name": "mysql"}, []environment.ServicePort{
			{Name: "mysql", Protocol: "TCP", Port: 3306},
		}),
		routeService("backend-mongodb", environment.ServiceKindMongoDB, "dev-cms", "10.1.1.14", map[string]string{"app.kubernetes.io/name": "mongodb"}, []environment.ServicePort{
			{Name: "mongodb", Protocol: "TCP", Port: 27017},
		}),
		routeService("redis-master", environment.ServiceKindRedis, "dev-cms", "10.1.1.15", map[string]string{"app.kubernetes.io/name": "redis"}, []environment.ServicePort{
			{Name: "tcp-redis", Protocol: "TCP", Port: 6379},
		}),
		routeService("postgresql", environment.ServiceKindPostgres, "dev-cms", "10.1.1.16", map[string]string{"app.kubernetes.io/name": "postgresql"}, []environment.ServicePort{
			{Name: "tcp-postgresql", Protocol: "TCP", Port: 5432},
		}),
		routeService("memcached", environment.ServiceKindMemcache, "dev-cms", "10.1.1.17", map[string]string{"app.kubernetes.io/name": "memcached"}, []environment.ServicePort{
			{Name: "memcache", Protocol: "TCP", Port: 11211},
		}),
	}

	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return services
		},
		RefreshInterval: 0,
	})

	expectResolvedRoute(t, reg, "dev-cms", "mysql", "phpmyadmin", 80, "http")
	expectResolvedRoute(t, reg, "dev-cms", "mongodb", "mongo-express", 8081, "http")
	expectResolvedRoute(t, reg, "dev-cms", "rabbitmq", "rabbitmq", 15672, "http")

	for _, target := range []string{"redis", "postgresql", "memcached"} {
		if _, err := reg.Resolve("dev-cms", target, 0); !errors.Is(err, ErrNoServicesAvailable) {
			t.Fatalf("expected no HTTP route for raw %s service, got %v", target, err)
		}
	}

	if _, err := reg.Resolve("dev-cms", "mysql", 3306); !errors.Is(err, ErrNoPortFound) {
		t.Fatalf("expected mysql:3306 to be rejected for HTTP routing, got %v", err)
	}
	if _, err := reg.Resolve("dev-cms", "mongodb", 27017); !errors.Is(err, ErrNoPortFound) {
		t.Fatalf("expected mongodb:27017 to be rejected for HTTP routing, got %v", err)
	}

	routes := reg.ListRoutes()
	if got := countRegistryRoutes(routes["dev-cms"]); got != 5 {
		t.Fatalf("expected exactly 5 visible proxy routes, got %d: %#v", got, routes)
	}
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindMySQL, "phpmyadmin")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindMongoDB, "mongo-express")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindRabbitMQ, "rabbitmq")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindRedis, "redis-master")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindPostgres, "postgresql")
}

func TestDiscoveryRegistryCreatesConsoleRoutesFromDatabaseServices(t *testing.T) {
	services := []environment.Service{
		routeService("mysql", environment.ServiceKindMySQL, "dev-cms", "10.1.1.13", map[string]string{"app.kubernetes.io/name": "mysql"}, []environment.ServicePort{
			{Name: "mysql", Protocol: "TCP", Port: 3306},
		}),
		routeService("backend-mongodb", environment.ServiceKindMongoDB, "dev-cms", "10.1.1.14", map[string]string{"app.kubernetes.io/name": "mongodb"}, []environment.ServicePort{
			{Name: "mongodb", Protocol: "TCP", Port: 27017},
		}),
		routeService("redis-master", environment.ServiceKindRedis, "dev-cms", "10.1.1.15", map[string]string{"app.kubernetes.io/name": "redis"}, []environment.ServicePort{
			{Name: "tcp-redis", Protocol: "TCP", Port: 6379},
		}),
		routeService("postgresql", environment.ServiceKindPostgres, "dev-cms", "10.1.1.16", map[string]string{"app.kubernetes.io/name": "postgresql"}, []environment.ServicePort{
			{Name: "tcp-postgresql", Protocol: "TCP", Port: 5432},
		}),
	}

	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return services
		},
		RefreshInterval: 0,
	})

	routes := reg.ListRoutes()
	if got := countRegistryRoutes(routes["dev-cms"]); got != 4 {
		t.Fatalf("expected exactly 4 discovered console routes, got %d: %#v", got, routes)
	}
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindMySQL, "mysql")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindMongoDB, "backend-mongodb")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindRedis, "redis-master")
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindPostgres, "postgresql")

	if _, err := reg.Resolve("dev-cms", "mysql", 0); !errors.Is(err, ErrNoServicesAvailable) {
		t.Fatalf("expected raw mysql console route to stay out of HTTP resolution, got %v", err)
	}
}

func TestDiscoveryRegistryPrefersHTTPSForPhpMyAdmin443Fallback(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return []environment.Service{
				routeService("phpmyadmin", environment.ServiceKindMySQL, "dev-cms", "10.1.1.10", map[string]string{"app.kubernetes.io/name": "phpmyadmin"}, []environment.ServicePort{
					{Name: "https", Protocol: "TCP", Port: 443},
				}),
			}
		},
	})

	expectResolvedRoute(t, reg, "dev-cms", "mysql", "phpmyadmin", 443, "https")
}

func TestDiscoveryRegistryIgnoresHeadlessAdminToolRoutes(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return []environment.Service{
				{
					Name:        "mysql-headless",
					Kind:        environment.ServiceKindMySQL,
					Environment: "dev-cms",
					Namespace:   "dev-cms",
					ClusterIP:   "None",
					Labels:      map[string]string{"app.kubernetes.io/name": "phpmyadmin"},
					Ports:       []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
				},
				{
					Name:        "rabbitmq-headless",
					Kind:        environment.ServiceKindRabbitMQ,
					Environment: "dev-cms",
					Namespace:   "dev-cms",
					ClusterIP:   "None",
					Labels:      map[string]string{"app.kubernetes.io/name": "rabbitmq"},
					Ports:       []environment.ServicePort{{Name: "http-stats", Protocol: "TCP", Port: 15672}},
				},
			}
		},
	})

	if _, err := reg.Resolve("dev-cms", "mysql", 0); !errors.Is(err, ErrNoServicesAvailable) {
		t.Fatalf("expected headless mysql admin route to be ignored, got %v", err)
	}
	if _, err := reg.Resolve("dev-cms", "rabbitmq", 0); !errors.Is(err, ErrNoServicesAvailable) {
		t.Fatalf("expected headless rabbitmq admin route to be ignored, got %v", err)
	}
}

func TestDiscoveryRegistryAllowsExplicitEnvPilotAdminUIRoute(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			service := routeService("custom-mysql-admin", environment.ServiceKindMySQL, "dev-cms", "10.1.1.10", map[string]string{
				environment.AdminUIDiscoveryLabel: "true",
			}, []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 8080}})
			service.Annotations = map[string]string{
				environment.ServiceProxyPortAnnotation: "8080",
			}
			return []environment.Service{service}
		},
	})

	expectResolvedRoute(t, reg, "dev-cms", "mysql", "custom-mysql-admin", 8080, "http")
}

func TestDiscoveryRegistryExplicitRabbitMQAdminUIPrefersManagementPort(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return []environment.Service{
				routeService("rabbitmq", environment.ServiceKindRabbitMQ, "dev-cms", "10.1.1.12", map[string]string{
					environment.AdminUIDiscoveryLabel: "true",
					"app.kubernetes.io/name":          "rabbitmq",
				}, []environment.ServicePort{
					{Name: "amqp", Protocol: "TCP", Port: 5672},
					{Name: "http-stats", Protocol: "TCP", Port: 15672},
				}),
			}
		},
	})

	expectResolvedRoute(t, reg, "dev-cms", "rabbitmq", "rabbitmq", 15672, "http")

	routes := reg.ListRoutes()
	if routePort := routes["dev-cms"]["rabbitmq"][0].Ports[0].Port; routePort != 15672 {
		t.Fatalf("expected listed RabbitMQ admin UI route to use management port 15672, got %d", routePort)
	}
}

func TestDiscoveryRegistryExplicitProxyPortWinsOverInferredPort(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			service := routeService("mongo-express", environment.ServiceKindMongoDB, "dev-cms", "10.1.1.20", map[string]string{
				environment.AdminUIDiscoveryLabel: "true",
				"app":                             "mongo-express",
			}, []environment.ServicePort{
				{Name: "http", Protocol: "TCP", Port: 8081},
				{Name: "custom-http", Protocol: "TCP", Port: 9090},
			})
			service.Annotations = map[string]string{
				environment.ServiceProxyPortAnnotation:   "9090",
				environment.ServiceProxySchemeAnnotation: "https",
			}
			return []environment.Service{service}
		},
	})

	expectResolvedRoute(t, reg, "dev-cms", "mongodb", "mongo-express", 9090, "https")
}

func TestDiscoveryRegistryInvalidExplicitProxyPortFallsBackSafely(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			service := routeService("mongo-express", environment.ServiceKindMongoDB, "dev-cms", "10.1.1.21", map[string]string{
				environment.AdminUIDiscoveryLabel: "true",
				"app":                             "mongo-express",
			}, []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 8081}})
			service.Annotations = map[string]string{
				environment.ServiceProxyPortAnnotation: "not-a-port",
			}
			return []environment.Service{service}
		},
	})

	expectResolvedRoute(t, reg, "dev-cms", "mongodb", "mongo-express", 8081, "http")
}

func TestDynamicRouteRegistryInvalidatesRemovedEnvironment(t *testing.T) {
	current := []environment.Service{
		{
			Name:        "phpmyadmin",
			Kind:        environment.ServiceKindMySQL,
			Environment: "kan-1733",
			Namespace:   "kan-1733",
			ClusterIP:   "10.1.1.11",
			Labels:      map[string]string{"app.kubernetes.io/name": "phpmyadmin"},
			Ports:       []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
		},
	}

	listAll := func() []environment.Service {
		return current
	}

	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices:  listAll,
		RefreshInterval:  time.Millisecond,
		ListEnvironments: nil,
		ListServices:     nil,
	})

	if _, err := reg.Resolve("kan-1733", "mysql", 0); err != nil {
		t.Fatalf("expected first resolve to pass: %v", err)
	}

	current = []environment.Service{}
	time.Sleep(10 * time.Millisecond)
	reg.Invalidate()

	if _, err := reg.Resolve("kan-1733", "mysql", 0); err == nil {
		t.Fatalf("expected no services after env removal")
	}
}

func TestDiscoveryRegistryRemovesDiscoveredConsoleRouteWhenServiceIsRemoved(t *testing.T) {
	current := []environment.Service{
		{
			Name:        "redis-master",
			Kind:        environment.ServiceKindRedis,
			Environment: "dev-cms",
			Namespace:   "dev-cms",
			ClusterIP:   "10.1.1.15",
			Labels:      map[string]string{"app.kubernetes.io/name": "redis"},
			Ports:       []environment.ServicePort{{Name: "tcp-redis", Protocol: "TCP", Port: 6379}},
		},
	}

	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return current
		},
		RefreshInterval: 0,
	})

	routes := reg.ListRoutes()
	expectListedRoute(t, routes, "dev-cms", environment.ServiceKindRedis, "redis-master")

	current = []environment.Service{}
	reg.Invalidate()

	routes = reg.ListRoutes()
	if got := countRegistryRoutes(routes["dev-cms"]); got != 0 {
		t.Fatalf("expected redis console route to be removed with service, got %d: %#v", got, routes)
	}
}

func TestDiscoveryRegistryRouteTimestampsRepresentNeverState(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return []environment.Service{}
		},
		RefreshInterval: time.Millisecond,
	})

	if routes := reg.ListRoutes(); len(routes) != 0 {
		t.Fatalf("expected no routes, got %#v", routes)
	}
	if reg.LastRouteUpdateAt().IsZero() {
		t.Fatalf("expected route cache refresh timestamp to be populated")
	}
	if !reg.LastSuccessfulRouteGenerationAt().IsZero() {
		t.Fatalf("expected no successful route generation timestamp without generated routes")
	}
}

func TestDiscoveryRegistryRouteTimestampsPopulateAfterRouteGeneration(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return []environment.Service{
				routeService("phpmyadmin", environment.ServiceKindMySQL, "dev-cms", "10.1.1.30", map[string]string{
					"app.kubernetes.io/name": "phpmyadmin",
				}, []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}}),
			}
		},
		RefreshInterval: time.Millisecond,
	})

	if _, err := reg.Resolve("dev-cms", "mysql", 0); err != nil {
		t.Fatalf("expected mysql route to resolve: %v", err)
	}
	if reg.LastRouteUpdateAt().IsZero() {
		t.Fatalf("expected route cache refresh timestamp")
	}
	if reg.LastSuccessfulRouteGenerationAt().IsZero() {
		t.Fatalf("expected successful route generation timestamp")
	}
}

func TestDiscoveryRegistryResolveAdminUI(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllAdminUI: func() []environment.AdminUI {
			return []environment.AdminUI{
				{
					Name:        "admin-console",
					Environment: "kan-1733",
					Namespace:   "kan-1733",
					ServiceName: "admin-console-svc",
					Port:        8443,
					Path:        "/admin",
				},
			}
		},
	})

	upstream, err := reg.Resolve("kan-1733", "admin", 0)
	if err != nil {
		t.Fatalf("expected admin ui upstream, got error: %v", err)
	}
	if upstream.ServiceKind != environment.ServiceKindAdminUI {
		t.Fatalf("unexpected service kind: %s", upstream.ServiceKind)
	}
	if upstream.URL.Host != "admin-console-svc.kan-1733.svc.cluster.local:8443" {
		t.Fatalf("unexpected upstream host: %s", upstream.URL.Host)
	}
	if upstream.Path != "/admin" {
		t.Fatalf("unexpected upstream path: %s", upstream.Path)
	}
}

func TestDiscoveryRegistryResolveAdminUIImagePathFallback(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllAdminUI: func() []environment.AdminUI {
			return []environment.AdminUI{
				{
					Name:        "admin-console",
					Environment: "kan-1733",
					Namespace:   "kan-1733",
					ServiceName: "admin-console-svc",
					Port:        80,
					Path:        "",
				},
			}
		},
	})

	upstream, err := reg.Resolve("kan-1733", "admin-ui", 0)
	if err != nil {
		t.Fatalf("expected admin ui upstream, got error: %v", err)
	}
	if upstream.Path != "/" {
		t.Fatalf("expected root path fallback, got: %s", upstream.Path)
	}
}

func TestDynamicRouteRegistryFallbackToListByEnvironmentOnEmptySnapshot(t *testing.T) {
	envServices := map[string][]environment.Service{
		"kan-1733": {
			{
				Name:        "phpmyadmin",
				Kind:        environment.ServiceKindMySQL,
				Environment: "kan-1733",
				Namespace:   "kan-1733",
				ClusterIP:   "10.1.1.11",
				Labels:      map[string]string{"app.kubernetes.io/name": "phpmyadmin"},
				Ports:       []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
			},
		},
	}

	reg := NewDiscoveryRegistry(func(environmentName string) []environment.Service {
		return envServices[environmentName]
	}, UpstreamRegistryConfig{
		RefreshInterval: time.Minute,
	})

	upstream, err := reg.Resolve("kan-1733", "mysql", 0)
	if err != nil {
		t.Fatalf("expected upstream via fallback list, got: %v", err)
	}
	if upstream.Environment != "kan-1733" {
		t.Fatalf("unexpected env: %s", upstream.Environment)
	}
}

func TestDiscoveryRegistryResolveWithRequestedPort(t *testing.T) {
	reg := NewDiscoveryRegistry(func(environmentName string) []environment.Service {
		return []environment.Service{
			{
				Name:        "rabbitmq.dev",
				Kind:        environment.ServiceKindRabbitMQ,
				Environment: "dev",
				Namespace:   "dev",
				ClusterIP:   "10.0.0.11",
				Labels:      map[string]string{"app.kubernetes.io/name": "rabbitmq"},
				Ports: []environment.ServicePort{
					{Name: "amqp", Protocol: "TCP", Port: 5672},
					{Name: "http-stats", Protocol: "TCP", Port: 15672},
				},
			},
		}
	}, UpstreamRegistryConfig{})

	upstream, err := reg.Resolve("dev", "rabbitmq.dev", 15672)
	if err != nil {
		t.Fatalf("expected upstream, got error: %v", err)
	}
	if upstream.Port != 15672 {
		t.Fatalf("expected requested port 15672, got %d", upstream.Port)
	}
}

func TestDiscoveryRegistryResolveNoMatch(t *testing.T) {
	reg := NewDiscoveryRegistry(func(environment string) []environment.Service {
		return nil
	}, UpstreamRegistryConfig{})

	if _, err := reg.Resolve("dev", "rabbitmq", 0); err == nil {
		t.Fatalf("expected no-match error")
	}
}

func TestDiscoveryRegistryCachesAdminUIByEnvironment(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllAdminUI: func() []environment.AdminUI {
			return []environment.AdminUI{
				{
					Name:        "admin-console",
					Environment: "kan-1733",
					Namespace:   "kan-1733",
					ServiceName: "admin-console",
					Port:        8080,
					Path:        "/admin",
				},
			}
		},
		RefreshInterval: 0,
	})

	adminUIs := reg.ListAdminUIByEnvironment("kan-1733")
	if len(adminUIs) != 1 {
		t.Fatalf("expected one cached admin UI entry, got %d", len(adminUIs))
	}
	if adminUIs[0].Path != "/admin" {
		t.Fatalf("unexpected admin UI path: %s", adminUIs[0].Path)
	}

	routes := reg.ListAdminUI()
	envEntries, ok := routes["kan-1733"]
	if !ok {
		t.Fatal("expected env entry in registry admin ui map")
	}
	if len(envEntries) != 1 {
		t.Fatalf("expected one admin UI entry in registry map, got %d", len(envEntries))
	}

	adminUIs[0].Path = "/changed"
	unchanged := reg.ListAdminUI()["kan-1733"][0]
	if unchanged.Path == "/changed" {
		t.Fatalf("registry cache should return deep copies")
	}
}

func TestBuildUpstreamURL(t *testing.T) {
	upstream, err := buildUpstreamURL("http", "10.0.0.11", 8080)
	if err != nil {
		t.Fatalf("expected parsed URL, got: %v", err)
	}
	if upstream == nil || upstream.Host != "10.0.0.11:8080" {
		t.Fatalf("unexpected upstream host: %v", upstream)
	}
}

func TestRouteSnapshotsDeepCopy(t *testing.T) {
	reg := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return []environment.Service{
				{
					Name:        "phpmyadmin",
					Kind:        environment.ServiceKindMySQL,
					Environment: "kan-1733",
					Namespace:   "kan-1733",
					ClusterIP:   "10.1.1.11",
					Labels:      map[string]string{"app.kubernetes.io/name": "phpmyadmin"},
					Ports:       []environment.ServicePort{{Name: "http", Protocol: "TCP", Port: 80}},
				},
			}
		},
		RefreshInterval: 0,
	})

	_, _ = reg.Resolve("kan-1733", "mysql", 0)
	routes := reg.ListRoutes()

	delete(routes["kan-1733"], string(environment.ServiceKindMySQL))
	_, err := reg.Resolve("kan-1733", "mysql", 0)
	if err != nil {
		t.Fatalf("expected deep copy to keep registry independent from caller mutation: %v", err)
	}
}

func routeService(name string, kind environment.ServiceKind, envName, clusterIP string, labels map[string]string, ports []environment.ServicePort) environment.Service {
	return environment.Service{
		Name:        name,
		Kind:        kind,
		Environment: envName,
		Namespace:   envName,
		ClusterIP:   clusterIP,
		Labels:      labels,
		Ports:       ports,
	}
}

func expectResolvedRoute(t *testing.T, reg *DiscoveryRegistry, envName, target, serviceName string, port int32, scheme string) {
	t.Helper()

	upstream, err := reg.Resolve(envName, target, 0)
	if err != nil {
		t.Fatalf("expected %s route, got error: %v", target, err)
	}
	if upstream.ServiceName != serviceName {
		t.Fatalf("expected %s route to target service %s, got %s", target, serviceName, upstream.ServiceName)
	}
	if upstream.Port != port {
		t.Fatalf("expected %s route port %d, got %d", target, port, upstream.Port)
	}
	if upstream.URL == nil {
		t.Fatalf("expected %s route URL", target)
	}
	if upstream.URL.Scheme != scheme {
		t.Fatalf("expected %s route scheme %s, got %s", target, scheme, upstream.URL.Scheme)
	}
}

func expectListedRoute(t *testing.T, routes map[string]map[string][]environment.Service, envName string, kind environment.ServiceKind, serviceName string) {
	t.Helper()

	for _, service := range routes[envName][string(kind)] {
		if service.Name == serviceName {
			return
		}
	}
	t.Fatalf("expected listed %s route for service %s in %s, got %#v", kind, serviceName, envName, routes)
}

func countRegistryRoutes(routesByKind map[string][]environment.Service) int {
	total := 0
	for _, routes := range routesByKind {
		total += len(routes)
	}
	return total
}
