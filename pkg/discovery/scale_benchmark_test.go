package discovery

import (
	"context"
	"fmt"
	goruntime "runtime"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
)

const (
	scaleNamespaceCount = 2500
	scaleServiceCount   = 10000
)

func BenchmarkInformerInitialSync2500Namespaces10000Services(b *testing.B) {
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		objects := scaleRuntimeObjects(scaleNamespaceCount)
		client := fake.NewSimpleClientset(objects...)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)

		namespaceDiscovery := NewNamespaceDiscovery(client, ListOptions{SyncTimeout: 20 * time.Second})
		serviceDiscovery := NewServiceDiscovery(client, ServiceListOptions{SyncTimeout: 20 * time.Second})

		var before, after goruntime.MemStats
		goruntime.GC()
		goruntime.ReadMemStats(&before)
		startedAt := time.Now()
		b.StartTimer()

		if err := namespaceDiscovery.Start(ctx); err != nil {
			cancel()
			b.Fatalf("start namespace discovery: %v", err)
		}
		if err := serviceDiscovery.Start(ctx); err != nil {
			cancel()
			b.Fatalf("start service discovery: %v", err)
		}
		if got := namespaceDiscovery.Count(); got != scaleNamespaceCount {
			cancel()
			b.Fatalf("expected %d namespaces, got %d", scaleNamespaceCount, got)
		}
		counts := serviceDiscovery.CountTotalByKind()
		if got := counts["mysql"] + counts["mongodb"] + counts["rabbitmq"] + counts["redis"]; got != scaleServiceCount {
			cancel()
			b.Fatalf("expected %d services, got %d", scaleServiceCount, got)
		}

		b.StopTimer()
		goruntime.ReadMemStats(&after)
		b.ReportMetric(float64(time.Since(startedAt).Milliseconds()), "sync_ms")
		b.ReportMetric(float64(after.Alloc-before.Alloc)/1024/1024, "heap_delta_mb")
		cancel()
	}
}

func BenchmarkServiceDiscoveryListByEnvironmentAtScale(b *testing.B) {
	client := fake.NewSimpleClientset(scaleRuntimeObjects(scaleNamespaceCount)...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	serviceDiscovery := NewServiceDiscovery(client, ServiceListOptions{SyncTimeout: 20 * time.Second})
	if err := serviceDiscovery.Start(ctx); err != nil {
		b.Fatalf("start service discovery: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		envName := fmt.Sprintf("env-%04d", i%scaleNamespaceCount)
		services := serviceDiscovery.ListByEnvironment(envName)
		if len(services) != 4 {
			b.Fatalf("expected 4 services for %s, got %d", envName, len(services))
		}
	}
}

func BenchmarkServiceDiscoveryDeleteInvalidationAtScale(b *testing.B) {
	client := fake.NewSimpleClientset(scaleRuntimeObjects(scaleNamespaceCount)...)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	serviceDiscovery := NewServiceDiscovery(client, ServiceListOptions{SyncTimeout: 20 * time.Second})
	if err := serviceDiscovery.Start(ctx); err != nil {
		b.Fatalf("start service discovery: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		envName := fmt.Sprintf("env-%04d", i%scaleNamespaceCount)
		serviceDiscovery.deleteFromNamespace(envName, "mysql."+envName)
	}
}

func scaleRuntimeObjects(namespaceCount int) []k8sruntime.Object {
	objects := make([]k8sruntime.Object, 0, namespaceCount*5)
	for i := 0; i < namespaceCount; i++ {
		envName := fmt.Sprintf("env-%04d", i)
		objects = append(objects, &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name:   envName,
				Labels: map[string]string{DefaultEnvironmentNamespaceLabel: "true"},
			},
		})
		for _, kind := range []string{"mysql", "mongodb", "rabbitmq", "redis"} {
			objects = append(objects, scaleService(kind, envName))
		}
	}
	return objects
}

func scaleService(kind, envName string) k8sruntime.Object {
	port := int32(3306)
	switch kind {
	case "mongodb":
		port = 27017
	case "rabbitmq":
		port = 15672
	case "redis":
		port = 6379
	}

	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:      kind + "." + envName,
			Namespace: envName,
			Labels: map[string]string{
				"envpilot.io/environment": envName,
				"envpilot.io/tool":        kind,
			},
		},
		Spec: corev1.ServiceSpec{
			ClusterIP: fmt.Sprintf("10.%d.%d.%d", (port/100)%255, len(envName)%255, port%255),
			Ports: []corev1.ServicePort{
				{
					Name:       kind,
					Protocol:   corev1.ProtocolTCP,
					Port:       port,
					TargetPort: intstr.FromInt(int(port)),
				},
			},
		},
	}
}
