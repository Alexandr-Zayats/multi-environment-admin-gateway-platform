package proxy

import (
	"fmt"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
)

const (
	routeBenchmarkEnvironmentCount = 2500
	routeBenchmarkServiceCount     = 10000
)

func BenchmarkRouteRegistryRegenerate10000Services(b *testing.B) {
	services := benchmarkServices(routeBenchmarkEnvironmentCount)
	registry := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return services
		},
		RefreshInterval: time.Hour,
	})

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		registry.Invalidate()
		routes := registry.ListRoutes()
		if len(routes) != routeBenchmarkEnvironmentCount {
			b.Fatalf("expected %d environments, got %d", routeBenchmarkEnvironmentCount, len(routes))
		}
	}
}

func BenchmarkRouteRegistryResolveCached10000Services(b *testing.B) {
	services := benchmarkServices(routeBenchmarkEnvironmentCount)
	registry := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return services
		},
		RefreshInterval: time.Hour,
	})
	if _, err := registry.Resolve("env-0000", "mysql", 0); err != nil {
		b.Fatalf("warm registry: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		envName := fmt.Sprintf("env-%04d", i%routeBenchmarkEnvironmentCount)
		upstream, err := registry.Resolve(envName, "rabbitmq", 0)
		if err != nil {
			b.Fatalf("resolve %s: %v", envName, err)
		}
		if upstream.Port != 15672 {
			b.Fatalf("unexpected port %d", upstream.Port)
		}
	}
}

func BenchmarkRouteRegistryInvalidate(b *testing.B) {
	registry := NewDiscoveryRegistry(nil, UpstreamRegistryConfig{
		ListAllServices: func() []environment.Service {
			return benchmarkServices(routeBenchmarkEnvironmentCount)
		},
	})

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		registry.Invalidate()
	}
}

func benchmarkServices(environmentCount int) []environment.Service {
	services := make([]environment.Service, 0, environmentCount*4)
	for i := 0; i < environmentCount; i++ {
		envName := fmt.Sprintf("env-%04d", i)
		services = append(services,
			benchmarkService("mysql."+envName, environment.ServiceKindMySQL, envName, 3306),
			benchmarkService("mongodb."+envName, environment.ServiceKindMongoDB, envName, 27017),
			benchmarkService("rabbitmq."+envName, environment.ServiceKindRabbitMQ, envName, 15672),
			benchmarkService("redis."+envName, environment.ServiceKindRedis, envName, 6379),
		)
	}
	return services
}

func benchmarkService(name string, kind environment.ServiceKind, envName string, port int32) environment.Service {
	return environment.Service{
		Name:        name,
		Kind:        kind,
		Environment: envName,
		Namespace:   envName,
		ClusterIP:   fmt.Sprintf("10.%d.%d.%d", (port/100)%255, len(envName)%255, port%255),
		Labels: map[string]string{
			"envpilot.io/environment": envName,
			"envpilot.io/tool":        string(kind),
		},
		Ports: []environment.ServicePort{
			{Name: string(kind), Protocol: "TCP", Port: port},
		},
	}
}
