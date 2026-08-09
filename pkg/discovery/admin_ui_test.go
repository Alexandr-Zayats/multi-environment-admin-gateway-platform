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

func TestAdminUIDiscoveryRecognizesLabeledServices(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewAdminUIDiscovery(client, AdminUIDiscoveryOptions{
		SyncTimeout: time.Second,
		EnvironmentLookup: func(name string) bool {
			return name == "kan-1733"
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start admin UI discovery: %v", err)
	}

	service := makeService("admin-console", "kan-1733", "10.0.0.55", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       80,
		NodePort:   30001,
		Name:       "http",
		TargetPort: intstr.FromInt(8080),
	})
	service.Labels = map[string]string{
		environment.AdminUIDiscoveryLabel: "true",
		environment.AdminUIServiceLabel:   "admin-console-svc",
		environment.AdminUIPathLabel:      "admin/",
	}
	service.Annotations = map[string]string{
		environment.ServiceProxyPortAnnotation:   "8088",
		environment.ServiceDisplayNameAnnotation: "Admin Console",
	}

	if _, err := client.CoreV1().Services("kan-1733").Create(ctx, &service, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create admin ui service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		adminUIs := disc.ListByEnvironment("kan-1733")
		if len(adminUIs) != 1 {
			return false
		}
		ui := adminUIs[0]
		return ui.ServiceName == "admin-console-svc" && ui.Port == 8088 && ui.Path == "/admin/" && ui.ClusterIP == "10.0.0.55"
	}) {
		t.Fatalf("expected one recognized admin UI entry, got %d", len(disc.ListByEnvironment("kan-1733")))
	}
}

func TestAdminUIDiscoveryUpdatesAndDeletesServices(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewAdminUIDiscovery(client, AdminUIDiscoveryOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: nil,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start admin UI discovery: %v", err)
	}

	service := makeService("admin-console", "kan-1733", "10.0.0.66", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       80,
		TargetPort: intstr.FromInt(80),
	})
	service.Labels = map[string]string{
		environment.AdminUIExposeLabel:    "true",
		environment.AdminUIDiscoveryLabel: "true",
	}

	if _, err := client.CoreV1().Services("kan-1733").Create(ctx, &service, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create admin ui service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		adminUIs := disc.ListByEnvironment("kan-1733")
		return len(adminUIs) == 1 && adminUIs[0].Port == 80 && adminUIs[0].Path == "/"
	}) {
		t.Fatalf("expected discovered admin UI entry with default values")
	}

	service.Labels[environment.AdminUIPortLabel] = "443"
	service.Labels[environment.AdminUIPathLabel] = "ui/"
	if _, err := client.CoreV1().Services("kan-1733").Update(ctx, &service, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update admin ui service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		adminUIs := disc.ListByEnvironment("kan-1733")
		return len(adminUIs) == 1 && adminUIs[0].Port == 443 && adminUIs[0].Path == "/ui/"
	}) {
		t.Fatalf("expected admin UI metadata updated to labeled values, got %+v", disc.ListByEnvironment("kan-1733"))
	}

	if err := client.CoreV1().Services("kan-1733").Delete(ctx, "admin-console", metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete admin ui service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		return len(disc.ListByEnvironment("kan-1733")) == 0
	}) {
		t.Fatalf("expected admin UI entry removed after delete")
	}
}

func TestAdminUIDiscoveryFiltersUnknownEnvironments(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewAdminUIDiscovery(client, AdminUIDiscoveryOptions{
		SyncTimeout: time.Second,
		EnvironmentLookup: func(name string) bool {
			return name == "dev"
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start admin UI discovery: %v", err)
	}

	svc := makeService("admin-console", "kan-1733", "10.0.0.77", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       80,
		TargetPort: intstr.FromInt(80),
	})
	svc.Labels = map[string]string{
		environment.AdminUIExposeLabel:    "true",
		environment.AdminUIDiscoveryLabel: "true",
	}

	if _, err := client.CoreV1().Services("kan-1733").Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create admin ui service in filtered namespace: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		return len(disc.ListByEnvironment("kan-1733")) == 0 && len(disc.ListByEnvironment("dev")) == 0
	}) {
		t.Fatalf("expected service in unknown environment to be ignored")
	}
}

func TestAdminUIDiscoveryAllowsExplicitAdminUILabelWithoutExposeLabel(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewAdminUIDiscovery(client, AdminUIDiscoveryOptions{
		SyncTimeout: time.Second,
		EnvironmentLookup: func(name string) bool {
			return name == "kan-1733"
		},
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start admin UI discovery: %v", err)
	}

	svc := makeService("admin-console", "kan-1733", "10.0.0.88", corev1.ServicePort{
		Protocol:   corev1.ProtocolTCP,
		Port:       80,
		TargetPort: intstr.FromInt(80),
	})
	svc.Labels = map[string]string{
		environment.AdminUIDiscoveryLabel: "true",
	}

	if _, err := client.CoreV1().Services("kan-1733").Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create admin ui service: %v", err)
	}

	if !waitForCondition(ctx, time.Second, func() bool {
		return len(disc.ListByEnvironment("kan-1733")) == 1
	}) {
		t.Fatalf("expected admin UI label without legacy expose label to be discovered")
	}
}

func TestAdminUIDiscoveryRecognizesStandardAdminUIServices(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewAdminUIDiscovery(client, AdminUIDiscoveryOptions{
		SyncTimeout:       time.Second,
		EnvironmentLookup: func(name string) bool { return name == "dev-cms" },
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start admin UI discovery: %v", err)
	}

	services := []corev1.Service{
		serviceFixture("mongo-express", map[string]string{"app": "mongo-express"}, servicePort("http", 8081)),
		serviceFixture("phpmyadmin", map[string]string{"app.kubernetes.io/name": "phpmyadmin"}, servicePort("http", 80), servicePort("https", 443)),
		serviceFixture("rabbitmq", map[string]string{"app.kubernetes.io/name": "rabbitmq"}, servicePort("amqp", 5672), servicePort("http-stats", 15672)),
		serviceFixture("mysql", map[string]string{"app.kubernetes.io/name": "mysql"}, servicePort("mysql", 3306)),
	}

	for _, svc := range services {
		if _, err := client.CoreV1().Services("dev-cms").Create(ctx, &svc, metav1.CreateOptions{}); err != nil {
			t.Fatalf("create admin ui candidate %q: %v", svc.Name, err)
		}
	}

	if !waitForCondition(ctx, 2*time.Second, func() bool {
		return len(disc.ListByEnvironment("dev-cms")) == 3
	}) {
		t.Fatalf("expected 3 admin UI entries, got %#v", disc.ListByEnvironment("dev-cms"))
	}

	ports := map[string]int32{}
	for _, adminUI := range disc.ListByEnvironment("dev-cms") {
		ports[adminUI.ServiceName] = adminUI.Port
	}

	expected := map[string]int32{
		"mongo-express": 8081,
		"phpmyadmin":    80,
		"rabbitmq":      15672,
	}
	for serviceName, port := range expected {
		if ports[serviceName] != port {
			t.Fatalf("expected %s admin UI port %d, got ports %#v", serviceName, port, ports)
		}
	}
}

func TestAdminUIDiscoveryIgnoresStandardAdminUIOutsideEnvironmentNamespace(t *testing.T) {
	svc := serviceFixture("phpmyadmin", map[string]string{"app.kubernetes.io/name": "phpmyadmin"}, servicePort("http", 80))
	adminUI, ok := adminUIFromService(&svc, func(name string) bool { return name == "dev-api" })
	if ok {
		t.Fatalf("expected admin UI outside environment namespace to be ignored, got %#v", adminUI)
	}
}
