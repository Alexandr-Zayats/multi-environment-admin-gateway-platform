package discovery

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/proxy"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
)

func TestDevCMSTopologyRegressionDiscoversServicesAdminUIsAndRoutes(t *testing.T) {
	client := fake.NewSimpleClientset(devCMSFixtureObjects()...)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	namespaceDiscovery := NewNamespaceDiscovery(client, ListOptions{SyncTimeout: time.Second})
	if err := namespaceDiscovery.Start(ctx); err != nil {
		t.Fatalf("start namespace discovery: %v", err)
	}

	environmentLookup := func(name string) bool {
		for _, env := range namespaceDiscovery.List() {
			if env.Name == name {
				return true
			}
		}
		return false
	}

	serviceDiscovery := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: environmentLookup,
	})
	if err := serviceDiscovery.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	adminUIDiscovery := NewAdminUIDiscovery(client, AdminUIDiscoveryOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: environmentLookup,
	})
	if err := adminUIDiscovery.Start(ctx); err != nil {
		t.Fatalf("start admin UI discovery: %v", err)
	}

	envs := namespaceDiscovery.List()
	if len(envs) != 1 || envs[0].Name != "dev-cms" {
		t.Fatalf("expected dev-cms environment to be discovered, got %#v", envs)
	}

	services := serviceDiscovery.ListByEnvironment("dev-cms")
	if len(services) != 6 {
		t.Fatalf("expected 6 non-headless dev-cms services in inventory, got %d: %#v", len(services), services)
	}
	for _, service := range services {
		if service.Name == "mysql-headless" || service.Name == "rabbitmq-headless" || service.Name == "redis-headless" {
			t.Fatalf("expected headless service to be excluded from inventory: %#v", services)
		}
	}

	diagnostics := serviceDiscovery.ServiceDiagnostics()
	if diagnostics.RawWatchedServices != 9 {
		t.Fatalf("expected all 9 services to be observed by informer, got %#v", diagnostics)
	}
	if diagnostics.IgnoredHeadlessServices != 3 {
		t.Fatalf("expected 3 ignored headless services, got %#v", diagnostics)
	}

	kinds := map[environment.ServiceKind]bool{}
	for _, service := range services {
		kinds[service.Kind] = true
	}
	for _, kind := range []environment.ServiceKind{
		environment.ServiceKindMySQL,
		environment.ServiceKindMongoDB,
		environment.ServiceKindRabbitMQ,
		environment.ServiceKindRedis,
	} {
		if !kinds[kind] {
			t.Fatalf("expected service kind %s in discovered inventory, got %#v", kind, kinds)
		}
	}

	adminUIs := adminUIDiscovery.ListByEnvironment("dev-cms")
	adminUIByName := map[string]environment.AdminUI{}
	for _, adminUI := range adminUIs {
		adminUIByName[adminUI.Name] = adminUI
	}
	for _, name := range []string{"phpmyadmin", "mongo-express", "rabbitmq-management"} {
		if _, ok := adminUIByName[name]; !ok {
			t.Fatalf("expected admin UI %s, got %#v", name, adminUIs)
		}
	}
	if len(adminUIs) != 3 {
		t.Fatalf("expected exactly 3 admin UIs, got %#v", adminUIs)
	}

	registry := proxy.NewDiscoveryRegistry(serviceDiscovery.ListByEnvironment, proxy.UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return serviceDiscovery.ListByEnvironment("dev-cms")
		},
		ListEnvironments: namespaceDiscovery.List,
		RefreshInterval:  0,
	})
	if err := registry.Start(ctx, 0); err != nil {
		t.Fatalf("start proxy registry: %v", err)
	}

	assertDevCMSRoute(t, registry, "mysql", "phpmyadmin", 80)
	assertDevCMSRoute(t, registry, "mongodb", "mongo-express", 8081)
	assertDevCMSRoute(t, registry, "rabbitmq", "rabbitmq", 15672)
	if _, err := registry.Resolve("dev-cms", "redis", 0); !errors.Is(err, proxy.ErrNoServicesAvailable) {
		t.Fatalf("expected raw redis service to stay out of HTTP resolution, got %v", err)
	}

	routes := registry.ListRoutes()
	devCMSRoutes := routes["dev-cms"]
	if len(devCMSRoutes[string(environment.ServiceKindMySQL)]) != 1 {
		t.Fatalf("expected only non-headless phpmyadmin mysql route, got %#v", devCMSRoutes[string(environment.ServiceKindMySQL)])
	}
	if len(devCMSRoutes[string(environment.ServiceKindRabbitMQ)]) != 1 {
		t.Fatalf("expected only non-headless rabbitmq management route, got %#v", devCMSRoutes[string(environment.ServiceKindRabbitMQ)])
	}
	if len(devCMSRoutes[string(environment.ServiceKindRedis)]) != 1 {
		t.Fatalf("expected discovered redis console route, got %#v", devCMSRoutes[string(environment.ServiceKindRedis)])
	}
	if total := countRoutes(devCMSRoutes); total != 4 {
		t.Fatalf("expected exactly 4 visible proxy routes, got %d: %#v", total, routes)
	}
}

func assertDevCMSRoute(t *testing.T, registry *proxy.DiscoveryRegistry, tool, serviceName string, port int32) {
	t.Helper()

	upstream, err := registry.Resolve("dev-cms", tool, 0)
	if err != nil {
		t.Fatalf("resolve %s route: %v", tool, err)
	}
	if upstream.ServiceName != serviceName || upstream.Port != port {
		t.Fatalf("expected %s route target %s:%d, got %s:%d", tool, serviceName, port, upstream.ServiceName, upstream.Port)
	}
}

func countRoutes(routesByKind map[string][]environment.Service) int {
	total := 0
	for _, routes := range routesByKind {
		total += len(routes)
	}
	return total
}

func devCMSFixtureObjects() []runtime.Object {
	return []runtime.Object{
		&corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: "dev-cms",
				Labels: map[string]string{
					DefaultEnvironmentNamespaceLabel: "true",
					"owner":                          "platform",
				},
			},
		},
		devCMSService("mysql", "10.0.0.10", map[string]string{
			"app.kubernetes.io/name":      "mysql",
			"app.kubernetes.io/component": "primary",
			"app.kubernetes.io/part-of":   "mysql",
		}, servicePortFixture("mysql", 3306)),
		devCMSService("mysql-headless", string(corev1.ClusterIPNone), map[string]string{
			"app.kubernetes.io/name": "mysql",
		}, servicePortFixture("mysql", 3306)),
		devCMSService("backend-mongodb", "10.0.0.11", map[string]string{
			"app.kubernetes.io/name":      "mongodb",
			"app.kubernetes.io/component": "mongodb",
		}, servicePortFixture("mongodb", 27017)),
		devCMSService("mongo-express", "10.0.0.12", map[string]string{
			"app": "mongo-express",
		}, servicePortFixture("http", 8081)),
		devCMSService("phpmyadmin", "10.0.0.13", map[string]string{
			"app.kubernetes.io/name": "phpmyadmin",
		}, servicePortFixture("http", 80), servicePortFixture("https", 443)),
		devCMSService("rabbitmq", "10.0.0.14", map[string]string{
			"app.kubernetes.io/name": "rabbitmq",
		}, servicePortFixture("amqp", 5672), servicePortFixture("http-stats", 15672)),
		devCMSService("rabbitmq-headless", string(corev1.ClusterIPNone), map[string]string{
			"app.kubernetes.io/name": "rabbitmq",
		}, servicePortFixture("amqp", 5672), servicePortFixture("http-stats", 15672)),
		devCMSService("redis-master", "10.0.0.15", map[string]string{
			"app.kubernetes.io/name":      "redis",
			"app.kubernetes.io/component": "master",
		}, servicePortFixture("tcp-redis", 6379)),
		devCMSService("redis-headless", string(corev1.ClusterIPNone), map[string]string{
			"app.kubernetes.io/name": "redis",
		}, servicePortFixture("tcp-redis", 6379)),
	}
}

func devCMSService(name, clusterIP string, labels map[string]string, ports ...corev1.ServicePort) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: "dev-cms",
			Labels:    labels,
		},
		Spec: corev1.ServiceSpec{
			ClusterIP: clusterIP,
			Ports:     ports,
		},
	}
}

func servicePortFixture(name string, port int32) corev1.ServicePort {
	return corev1.ServicePort{
		Name:       name,
		Protocol:   corev1.ProtocolTCP,
		Port:       port,
		TargetPort: intstr.FromInt(int(port)),
	}
}
