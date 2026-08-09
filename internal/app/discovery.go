package app

import (
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/discovery"
	kubernetesclient "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/kubernetes"
)

type DiscoveryService struct {
	KubernetesEnabled   bool
	NamespaceDiscovery  *discovery.NamespaceDiscovery
	ServiceDiscovery    *discovery.ServiceDiscovery
	AdminUIDiscovery    *discovery.AdminUIDiscovery
	HealthDiscovery     *discovery.HealthDiscovery
	LastWatchdog        discovery.WatchdogOptions
	SyncTimeout         time.Duration
}

func NewDiscoveryService(cfg *config.Config, k8sClient *kubernetesclient.Client, watchdog discovery.WatchdogOptions) *DiscoveryService {
	// Guard before accessing cfg fields to avoid nil dereference (SA5011).
	if cfg == nil || !cfg.Kubernetes.Enabled || k8sClient == nil {
		return &DiscoveryService{
			LastWatchdog: watchdog,
			SyncTimeout:  10 * time.Second,
		}
	}

	service := &DiscoveryService{
		KubernetesEnabled: cfg.Kubernetes.Enabled,
		LastWatchdog:      watchdog,
		SyncTimeout:       10 * time.Second,
	}

	service.NamespaceDiscovery = discovery.NewNamespaceDiscovery(k8sClient.Clientset(), discovery.ListOptions{
		LabelKey:    discovery.DefaultEnvironmentNamespaceLabel,
		SyncTimeout: service.SyncTimeout,
		Watchdog:    watchdog,
	})

	service.ServiceDiscovery = discovery.NewServiceDiscovery(k8sClient.Clientset(), discovery.ServiceListOptions{
		SyncTimeout:       service.SyncTimeout,
		Logger:            nil,
		Watchdog:          watchdog,
		EnvironmentLookup:  func(string) bool { return false },
	})

	service.AdminUIDiscovery = discovery.NewAdminUIDiscovery(k8sClient.Clientset(), discovery.AdminUIDiscoveryOptions{
		SyncTimeout:       service.SyncTimeout,
		EnvironmentLookup:  func(string) bool { return false },
		Watchdog:          watchdog,
	})

	service.HealthDiscovery = discovery.NewHealthDiscovery(k8sClient.Clientset(), discovery.HealthDiscoveryOptions{
		SyncTimeout:       service.SyncTimeout,
		EnvironmentLookup:  func(string) bool { return false },
	})

	return service
}
