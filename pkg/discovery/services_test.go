package discovery

import (
	"context"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
)

func TestServiceDiscoveryRecognizesConventionalDatabases(t *testing.T) {
	client := fake.NewSimpleClientset()

	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	services := []corev1.Service{
		makeService("mysql.dev", "dev", "10.0.0.10", corev1.ServicePort{
			Protocol:   corev1.ProtocolTCP,
			Port:       3306,
			TargetPort: intstrFromInt32(3306),
			NodePort:   30000,
			Name:       "mysql",
		}),
		makeService("rabbitmq.dev", "dev", "10.0.0.20", corev1.ServicePort{
			Protocol:   corev1.ProtocolTCP,
			Port:       5672,
			TargetPort: intstrFromInt32(5672),
			Name:       "amqp",
		}),
		makeService("redis.dev", "dev", "10.0.0.30", corev1.ServicePort{
			Protocol:   corev1.ProtocolTCP,
			Port:       6379,
			TargetPort: intstrFromInt32(6379),
		}),
		makeService("mongodb.dev", "dev", "10.0.0.40", corev1.ServicePort{
			Protocol:   corev1.ProtocolTCP,
			Port:       27017,
			TargetPort: intstrFromInt32(27017),
		}),
		makeService("http.dev", "dev", "10.0.0.55", corev1.ServicePort{
			Port: 80,
		}),
	}

	for _, svc := range services {
		if _, err := client.CoreV1().Services("dev").Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create service %q: %v", svc.Name, err)
		}
	}

	if !waitForCondition(ctx, 2*time.Second, func() bool {
		discovered := disc.ListByEnvironment("dev")
		return len(discovered) == 4
	}) {
		t.Fatalf("expected 4 discovered services, got %d", len(disc.ListByEnvironment("dev")))
	}
}

func TestServiceDiscoveryHandlesUpdatesAndDeletes(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout: time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	svc := makeService("mysql.staging", "staging", "10.0.0.10", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       3306,
		TargetPort: intstrFromInt32(3306),
	})
	if _, err := client.CoreV1().Services("staging").Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		services := disc.ListByEnvironment("staging")
		return len(services) == 1 && services[0].ClusterIP == "10.0.0.10"
	}) {
		t.Fatalf("expected service to appear with initial IP")
	}

	svc.Labels = map[string]string{"owner": "platform"}
	svc.Spec.ClusterIP = "10.0.0.11"
	if _, err := client.CoreV1().Services("staging").Update(ctx, &svc, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		services := disc.ListByEnvironment("staging")
		if len(services) != 1 {
			return false
		}
		return services[0].ClusterIP == "10.0.0.11" && services[0].Labels["owner"] == "platform"
	}) {
		t.Fatalf("expected service cache to include updated metadata")
	}

	if err := client.CoreV1().Services("staging").Delete(ctx, "mysql.staging", metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		return len(disc.ListByEnvironment("staging")) == 0
	}) {
		t.Fatalf("expected service to be removed on delete")
	}
}

func TestServiceDiscoveryFiltersByKnownEnvironments(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: func(name string) bool { return name == "dev" },
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	devSvc := makeService("mysql.dev", "dev", "10.0.0.15", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       3306,
		TargetPort: intstrFromInt32(3306),
	})
	stgSvc := makeService("mysql.stg", "stg", "10.0.0.16", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       3306,
		TargetPort: intstrFromInt32(3306),
	})

	if _, err := client.CoreV1().Services("dev").Create(ctx, &devSvc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create dev service: %v", err)
	}
	if _, err := client.CoreV1().Services("stg").Create(ctx, &stgSvc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create stg service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		services := disc.ListByEnvironment("dev")
		return len(services) == 1
	}) {
		t.Fatalf("expected 1 service in dev env, got %d", len(disc.ListByEnvironment("dev")))
	}
	if !waitForCondition(ctx, time.Second, func() bool {
		return len(disc.ListByEnvironment("stg")) == 0
	}) {
		t.Fatalf("expected no services in stg env")
	}
}

func TestServiceDiscoveryDiscoversServicesInEnvironmentNamespace(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: func(name string) bool { return name == "dev-cms" },
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	services := []corev1.Service{
		makeService("mysql", "dev-cms", "10.0.0.10", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 3306}),
		makeService("backend-mongodb", "dev-cms", "10.0.0.11", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 27017}),
		makeService("rabbitmq", "dev-cms", "10.0.0.12", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 15672}),
		makeService("redis-master", "dev-cms", "10.0.0.13", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 6379}),
		makeService("postgresql", "dev-cms", "10.0.0.14", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 5432}),
	}

	for _, svc := range services {
		if _, err := client.CoreV1().Services(svc.Namespace).Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create service %q: %v", svc.Name, err)
		}
	}

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	if !waitForCondition(ctx, 2*time.Second, func() bool {
		return len(disc.ListByEnvironment("dev-cms")) == 5
	}) {
		t.Fatalf("expected 5 discovered services in environment namespace, got %#v", disc.ListByEnvironment("dev-cms"))
	}

	kinds := map[environment.ServiceKind]bool{}
	for _, svc := range disc.ListByEnvironment("dev-cms") {
		kinds[svc.Kind] = true
		if svc.Environment != "dev-cms" {
			t.Fatalf("expected service environment to be namespace dev-cms, got %q", svc.Environment)
		}
	}
	for _, kind := range []environment.ServiceKind{
		environment.ServiceKindMySQL,
		environment.ServiceKindMongoDB,
		environment.ServiceKindRabbitMQ,
		environment.ServiceKindRedis,
		environment.ServiceKindPostgres,
	} {
		if !kinds[kind] {
			t.Fatalf("expected discovered kind %s, got %#v", kind, kinds)
		}
	}
}

func TestServiceDiscoveryIgnoresServicesOutsideEnvironmentNamespace(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: func(name string) bool { return name == "dev-cms" },
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	svc := makeService("mysql", "default", "10.0.0.10", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 3306})
	if _, err := client.CoreV1().Services("default").Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		return disc.Count() == 0
	}) {
		t.Fatalf("expected service outside environment namespace to be ignored, got %d", disc.Count())
	}
}

func TestServiceDiscoveryDiagnosticsSeparateRawClassifiedAndIgnoredServices(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: func(name string) bool { return name == "dev-cms" },
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}

	services := []corev1.Service{
		serviceFixture("mysql", map[string]string{"app.kubernetes.io/name": "mysql"}, servicePort("mysql", 3306)),
		serviceFixture("phpmyadmin", map[string]string{"app.kubernetes.io/name": "phpmyadmin"}, servicePort("http", 80)),
		serviceFixture("mysql-headless", map[string]string{"app.kubernetes.io/name": "mysql"}, servicePort("mysql", 3306)),
		serviceFixture("unknown-api", map[string]string{"app": "unknown-api"}, servicePort("http", 8080)),
		makeService("rabbitmq", "default", "10.0.0.20", servicePort("amqp", 5672)),
	}
	services[2].Spec.ClusterIP = corev1.ClusterIPNone

	for _, svc := range services {
		if _, err := client.CoreV1().Services(svc.Namespace).Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create service %s/%s: %v", svc.Namespace, svc.Name, err)
		}
	}

	if !waitForCondition(ctx, 2*time.Second, func() bool {
		return disc.ServiceDiagnostics().RawWatchedServices == 5
	}) {
		t.Fatalf("expected raw service diagnostics to be populated, got %#v", disc.ServiceDiagnostics())
	}

	diagnostics := disc.ServiceDiagnostics()
	if diagnostics.RawWatchedServices != 5 {
		t.Fatalf("expected raw watched services 5, got %d", diagnostics.RawWatchedServices)
	}
	if diagnostics.ServicesInEnvironmentNamespaces != 4 {
		t.Fatalf("expected 4 services in environment namespaces, got %d", diagnostics.ServicesInEnvironmentNamespaces)
	}
	if diagnostics.IgnoredNonEnvironmentServices != 1 {
		t.Fatalf("expected 1 non-environment service ignored, got %d", diagnostics.IgnoredNonEnvironmentServices)
	}
	if diagnostics.IgnoredHeadlessServices != 1 {
		t.Fatalf("expected 1 headless service, got %d", diagnostics.IgnoredHeadlessServices)
	}
	if diagnostics.ClassifiedServices != 2 {
		t.Fatalf("expected 2 classified services, got %d", diagnostics.ClassifiedServices)
	}
	if diagnostics.ClassifiedServiceKinds[string(environment.ServiceKindMySQL)] != 2 {
		t.Fatalf("expected mysql classified count 2, got %#v", diagnostics.ClassifiedServiceKinds)
	}
	if diagnostics.AdminUICandidates != 1 {
		t.Fatalf("expected 1 admin UI candidate, got %d", diagnostics.AdminUICandidates)
	}
	if diagnostics.LastSyncAt.IsZero() || diagnostics.LastEventAt.IsZero() {
		t.Fatalf("expected sync and event timestamps, got sync=%s event=%s", diagnostics.LastSyncAt, diagnostics.LastEventAt)
	}
	if len(diagnostics.LastClassifierWarnings) == 0 {
		t.Fatalf("expected classifier warning for unknown service")
	}
}

func TestServiceDiscoveryDoesNotRequireEnvPilotLabelOnService(t *testing.T) {
	svc := makeService("mysql", "dev-cms", "10.0.0.10", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 3306})
	discovered, ok := serviceFromObject(&svc, func(name string) bool { return name == "dev-cms" })
	if !ok {
		t.Fatalf("expected service without envpilot.io/environment label to be discovered")
	}
	if discovered.Kind != environment.ServiceKindMySQL || discovered.Environment != "dev-cms" {
		t.Fatalf("unexpected discovered service: %#v", discovered)
	}
}

func TestServiceDiscoveryFiltersHeadlessServices(t *testing.T) {
	tests := []struct {
		name string
		svc  corev1.Service
	}{
		{
			name: "cluster ip none",
			svc:  makeService("mysql", "dev-cms", string(corev1.ClusterIPNone), servicePort("mysql", 3306)),
		},
		{
			name: "empty cluster ip",
			svc:  makeService("mysql", "dev-cms", "", servicePort("mysql", 3306)),
		},
		{
			name: "headless suffix with allocated ip",
			svc:  makeService("mysql-headless", "dev-cms", "10.0.0.10", servicePort("mysql", 3306)),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, ok := serviceFromObject(&tt.svc, func(name string) bool { return name == "dev-cms" }); ok {
				t.Fatalf("expected %s to be filtered as headless", tt.svc.Name)
			}
			observed := serviceObservation(&tt.svc, func(name string) bool { return name == "dev-cms" })
			if !observed.Headless || observed.IgnoreReason != "headless_service" || observed.Classified {
				t.Fatalf("expected headless diagnostic observation, got %#v", observed)
			}
		})
	}
}

func TestServiceDiscoverySupportsExplicitEnvPilotServiceLabels(t *testing.T) {
	svc := makeService("primary-database", "dev-cms", "10.0.0.10", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 3306})
	svc.Labels = map[string]string{
		environment.ServiceToolLabel: "mongodb",
		"app.kubernetes.io/name":     "mysql",
	}

	discovered, ok := serviceFromObject(&svc, func(name string) bool { return name == "dev-cms" })
	if !ok {
		t.Fatalf("expected explicitly labeled service to be discovered")
	}
	if discovered.Kind != environment.ServiceKindMongoDB {
		t.Fatalf("expected explicit envpilot label to override fallback, got %s", discovered.Kind)
	}
}

func TestServiceDiscoveryExplicitProxyPortOverridesInferredPort(t *testing.T) {
	svc := serviceFixture("custom-mongo-admin", map[string]string{
		environment.AdminUIDiscoveryLabel: "true",
		environment.ServiceToolLabel:      "mongodb",
	}, servicePort("http", 8081), servicePort("admin", 9090))
	svc.Annotations = map[string]string{
		environment.ServiceProxyPortAnnotation: "9090",
	}

	observed := serviceObservation(&svc, func(name string) bool { return name == "dev-cms" })
	if !observed.Classified {
		t.Fatalf("expected service to be classified")
	}
	if observed.Kind != environment.ServiceKindMongoDB {
		t.Fatalf("expected explicit tool mongodb, got %s", observed.Kind)
	}
	if !observed.AdminUICandidate {
		t.Fatalf("expected explicit admin UI service to be an admin UI candidate")
	}
	if observed.Port != 9090 {
		t.Fatalf("expected explicit proxy port 9090, got %d", observed.Port)
	}
	if len(observed.ClassifierWarnings) != 0 {
		t.Fatalf("expected no warnings, got %#v", observed.ClassifierWarnings)
	}
}

func TestServiceDiscoveryInvalidExplicitProxyPortWarnsAndFallsBack(t *testing.T) {
	svc := serviceFixture("mongo-express", map[string]string{
		environment.AdminUIDiscoveryLabel: "true",
		environment.ServiceToolLabel:      "mongodb",
		"app":                             "mongo-express",
	}, servicePort("http", 8081))
	svc.Annotations = map[string]string{
		environment.ServiceProxyPortAnnotation: "not-a-port",
	}

	observed := serviceObservation(&svc, func(name string) bool { return name == "dev-cms" })
	if !observed.Classified || !observed.AdminUICandidate {
		t.Fatalf("expected service to remain classified as admin UI, got %#v", observed)
	}
	if observed.Port != 8081 {
		t.Fatalf("expected fallback admin UI port 8081, got %d", observed.Port)
	}
	if len(observed.ClassifierWarnings) == 0 {
		t.Fatalf("expected invalid proxy port warning")
	}
}

func TestServiceDiscoveryLegacyServiceKindLabelStillWorks(t *testing.T) {
	svc := makeService("primary-database", "dev-cms", "10.0.0.10", corev1.ServicePort{Protocol: corev1.ProtocolTCP, Port: 3306})
	svc.Labels = map[string]string{
		environment.ServiceKindLabel: "mongodb",
	}

	discovered, ok := serviceFromObject(&svc, func(name string) bool { return name == "dev-cms" })
	if !ok {
		t.Fatalf("expected legacy envpilot service-kind label to be supported")
	}
	if discovered.Kind != environment.ServiceKindMongoDB {
		t.Fatalf("expected legacy service-kind label to classify mongodb, got %s", discovered.Kind)
	}
}

func TestServiceDiscoveryClassifiesStandardHelmAndBitnamiServices(t *testing.T) {
	tests := []struct {
		name     string
		service  corev1.Service
		expected environment.ServiceKind
	}{
		{
			name: "mysql by app label",
			service: serviceFixture("mysql", map[string]string{
				"app.kubernetes.io/name": "mysql",
			}, servicePort("mysql", 3306)),
			expected: environment.ServiceKindMySQL,
		},
		{
			name:     "mysql by port",
			service:  serviceFixture("primary-db", nil, servicePort("mysql", 3306)),
			expected: environment.ServiceKindMySQL,
		},
		{
			name: "backend mongodb by app label",
			service: serviceFixture("backend-mongodb", map[string]string{
				"app.kubernetes.io/name": "mongodb",
			}, servicePort("mongodb", 27017)),
			expected: environment.ServiceKindMongoDB,
		},
		{
			name: "mongo express as mongodb inventory",
			service: serviceFixture("mongo-express", map[string]string{
				"app": "mongo-express",
			}, servicePort("http", 8081)),
			expected: environment.ServiceKindMongoDB,
		},
		{
			name: "phpmyadmin as mysql inventory",
			service: serviceFixture("phpmyadmin", map[string]string{
				"app.kubernetes.io/name": "phpmyadmin",
			}, servicePort("http", 80), servicePort("https", 443)),
			expected: environment.ServiceKindMySQL,
		},
		{
			name: "rabbitmq management port named http-stats",
			service: serviceFixture("rabbitmq", map[string]string{
				"app.kubernetes.io/name": "rabbitmq",
			}, servicePort("amqp", 5672), servicePort("http-stats", 15672)),
			expected: environment.ServiceKindRabbitMQ,
		},
		{
			name: "rabbitmq management port named stats (Bitnami chart)",
			service: serviceFixture("rabbitmq", map[string]string{
				"app.kubernetes.io/name": "rabbitmq",
			}, servicePort("amqp", 5672), servicePort("stats", 15672)),
			expected: environment.ServiceKindRabbitMQ,
		},
		{
			name: "redis master by app label",
			service: serviceFixture("redis-master", map[string]string{
				"app.kubernetes.io/name": "redis",
			}, servicePort("tcp-redis", 6379)),
			expected: environment.ServiceKindRedis,
		},
		{
			name: "postgresql by app label",
			service: serviceFixture("postgresql", map[string]string{
				"app.kubernetes.io/name": "postgresql",
			}, servicePort("tcp-postgresql", 5432)),
			expected: environment.ServiceKindPostgres,
		},
		{
			name: "memcached by app label",
			service: serviceFixture("memcached", map[string]string{
				"app.kubernetes.io/name": "memcached",
			}, servicePort("memcache", 11211)),
			expected: environment.ServiceKindMemcache,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			discovered, ok := serviceFromObject(&tt.service, func(name string) bool { return name == "dev-cms" })
			if !ok {
				t.Fatalf("expected service to be discovered")
			}
			if discovered.Kind != tt.expected {
				t.Fatalf("expected kind %s, got %s", tt.expected, discovered.Kind)
			}
			if discovered.Environment != "dev-cms" {
				t.Fatalf("expected namespace-scoped environment dev-cms, got %q", discovered.Environment)
			}
		})
	}
}

func TestRabbitMQAdminUICandidatePortNames(t *testing.T) {
	isCandidate := func(svc corev1.Service) bool {
		return isAdminUIServiceCandidate(&svc, environment.ServiceKindRabbitMQ)
	}
	labels := map[string]string{"app.kubernetes.io/name": "rabbitmq"}

	// Standard port number always works
	if !isCandidate(serviceFixture("rabbitmq", labels, servicePort("amqp", 5672), servicePort("http-stats", 15672))) {
		t.Error("expected candidate when port 15672 is present with name http-stats")
	}
	// Bitnami chart names the port "stats"
	if !isCandidate(serviceFixture("rabbitmq", labels, servicePort("amqp", 5672), servicePort("stats", 15672))) {
		t.Error("expected candidate when port 15672 is present with name stats")
	}
	// Non-standard port with management name
	if !isCandidate(serviceFixture("rabbitmq", labels, servicePort("amqp", 5672), servicePort("management", 8080))) {
		t.Error("expected candidate when port named management is present")
	}
	// Only AMQP port: no management port available → not a candidate
	if isCandidate(serviceFixture("rabbitmq", labels, servicePort("amqp", 5672))) {
		t.Error("expected NOT candidate when only AMQP port 5672 is present")
	}
}

func TestServiceDiscoveryDoesNotClassifyQueueControlPorts(t *testing.T) {
	tests := []struct {
		name string
		port int32
	}{
		{name: "epmd", port: 4369},
		{name: "erlang distribution", port: 25672},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := serviceFixture("rabbitmq-control", map[string]string{
				"app.kubernetes.io/name": "rabbitmq",
			}, servicePort("control", tt.port))
			if _, ok := serviceFromObject(&svc, func(name string) bool { return name == "dev-cms" }); ok {
				t.Fatalf("expected rabbitmq service with only port %d to be ignored", tt.port)
			}
			observed := serviceObservation(&svc, func(name string) bool { return name == "dev-cms" })
			if observed.Classified {
				t.Fatalf("expected control port service to remain unclassified, got %#v", observed)
			}
		})
	}
}

func TestServiceDiscoveryParsesPortTargets(t *testing.T) {
	serviceType, environmentName, ok := parseService("mongodb.test")
	if !ok {
		t.Fatalf("expected parse success for mongodb service")
	}
	if serviceType != environment.ServiceKindMongoDB || environmentName != "test" {
		t.Fatalf("unexpected parse result: %s %s", serviceType, environmentName)
	}
}

func makeService(name, namespace, clusterIP string, port corev1.ServicePort) corev1.Service {
	return corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: corev1.ServiceSpec{
			ClusterIP: clusterIP,
			Ports:     []corev1.ServicePort{port},
		},
	}
}

func serviceFixture(name string, labels map[string]string, ports ...corev1.ServicePort) corev1.Service {
	svc := makeService(name, "dev-cms", "10.0.0.10", ports[0])
	svc.Labels = labels
	svc.Spec.Ports = ports
	return svc
}

func servicePort(name string, port int32) corev1.ServicePort {
	return corev1.ServicePort{
		Name:       name,
		Protocol:   corev1.ProtocolTCP,
		Port:       port,
		TargetPort: intstr.FromInt(int(port)),
	}
}

func intstrFromInt32(v int32) intstr.IntOrString {
	return intstr.FromInt(int(v))
}

func TestClassifierSkipsKnownApplicationServices(t *testing.T) {
	knownNames := []string{
		"frontend", "backend", "api", "rest",
		"nuxt", "next", "heimdall", "iris", "web", "app",
	}

	envLookup := func(ns string) bool { return ns == "dev-cms" }

	for _, name := range knownNames {
		t.Run(name, func(t *testing.T) {
			svc := makeService(name, "dev-cms", "10.0.0.5", servicePort("http", 8080))
			observed := serviceObservation(&svc, envLookup)

			if observed.Classified {
				t.Errorf("%s: expected not classified, but was classified as %s", name, observed.Kind)
			}
			if observed.IgnoreReason != "known_application_service" {
				t.Errorf("%s: expected ignore_reason=known_application_service, got %q", name, observed.IgnoreReason)
			}
			if len(observed.ClassifierWarnings) != 0 {
				t.Errorf("%s: expected no classifier warnings, got %v", name, observed.ClassifierWarnings)
			}
		})
	}
}

func TestClassifierStillWarnsForUnknownServices(t *testing.T) {
	svc := makeService("some-unknown-svc", "dev-cms", "10.0.0.5", servicePort("http", 9999))
	envLookup := func(ns string) bool { return ns == "dev-cms" }

	observed := serviceObservation(&svc, envLookup)

	if observed.Classified {
		t.Fatalf("expected unclassified service, got kind %s", observed.Kind)
	}
	if observed.IgnoreReason != "no_classifier_match" {
		t.Fatalf("expected ignore_reason=no_classifier_match, got %q", observed.IgnoreReason)
	}
	if len(observed.ClassifierWarnings) == 0 {
		t.Fatal("expected classifier warning for truly unknown service, got none")
	}
}
