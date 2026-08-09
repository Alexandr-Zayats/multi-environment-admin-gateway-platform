package inventory

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
)

type ToolAccessFunc func(tool string) bool
type ToolLaunchAccessFunc func(env environment.Environment, tool string) bool

type AdminUIItem struct {
	Environment     string `json:"environment"`
	Namespace       string `json:"namespace"`
	Tool            string `json:"tool"`
	Kind            string `json:"kind"`
	ServiceName     string `json:"serviceName"`
	Port            int32  `json:"port"`
	Scheme          string `json:"scheme"`
	Route           string `json:"route"`
	Status          string `json:"status"`
	LaunchAllowed   bool   `json:"launchAllowed"`
	ForbiddenReason string `json:"forbiddenReason,omitempty"`
}

type DatabaseItem struct {
	Environment        string                  `json:"environment"`
	Namespace          string                  `json:"namespace"`
	Kind               environment.ServiceKind `json:"kind"`
	ServiceName        string                  `json:"serviceName"`
	Port               int32                   `json:"port"`
	ProxyAvailable     bool                    `json:"proxyAvailable"`
	AdminUIServiceName string                  `json:"adminUiServiceName,omitempty"`
	AdminUIRoute       string                  `json:"adminUiRoute,omitempty"`
}

type QueueItem struct {
	Environment         string                  `json:"environment"`
	Namespace           string                  `json:"namespace"`
	Kind                environment.ServiceKind `json:"kind"`
	ServiceName         string                  `json:"serviceName"`
	Port                int32                   `json:"port"`
	ManagementAvailable bool                    `json:"managementAvailable"`
	ManagementRoute     string                  `json:"managementRoute,omitempty"`
}

type ServiceItem struct {
	Environment string                    `json:"environment"`
	Namespace   string                    `json:"namespace"`
	Kind        environment.ServiceKind   `json:"kind"`
	ServiceName string                    `json:"serviceName"`
	ClusterIP   string                    `json:"clusterIP"`
	Ports       []environment.ServicePort `json:"ports"`
}

type Builder struct {
	Environments          []environment.Environment
	ServicesByEnvironment map[string][]environment.Service
	Routes                map[string]map[string][]environment.Service
	CanUseTool            ToolAccessFunc
	CanLaunchTool         ToolLaunchAccessFunc
}

func (b Builder) AdminUIs() []AdminUIItem {
	items := make([]AdminUIItem, 0)
	for _, env := range b.Environments {
		byTool := b.Routes[env.Name]
		for _, tool := range []string{"mysql", "mongodb", "rabbitmq", "redis", "postgresql", "memcached"} {
			if !b.allowed(tool) {
				continue
			}
			for _, svc := range byTool[tool] {
				port := firstRoutePort(svc)
				if port == 0 {
					continue
				}
				items = append(items, AdminUIItem{
					Environment:     env.Name,
					Namespace:       svc.Namespace,
					Tool:            tool,
					Kind:            "admin-ui",
					ServiceName:     svc.Name,
					Port:            port,
					Scheme:          schemeForPort(port),
					Route:           routeForTool(tool, env.Name),
					Status:          "available",
					LaunchAllowed:   b.canLaunch(env, tool),
					ForbiddenReason: b.forbiddenReason(env, tool),
				})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Environment == items[j].Environment {
			return items[i].Tool < items[j].Tool
		}
		return items[i].Environment < items[j].Environment
	})
	return items
}

func (b Builder) canLaunch(env environment.Environment, tool string) bool {
	if b.CanLaunchTool == nil {
		return true
	}
	return b.CanLaunchTool(env, tool)
}

func (b Builder) forbiddenReason(env environment.Environment, tool string) string {
	if b.canLaunch(env, tool) {
		return ""
	}
	return "Access restricted: contact platform team"
}

func (b Builder) Databases() []DatabaseItem {
	items := make([]DatabaseItem, 0)
	for _, env := range b.Environments {
		for _, svc := range b.ServicesByEnvironment[env.Name] {
			tool := toolForKind(svc.Kind)
			if !isDatabaseKind(svc.Kind) || !b.allowed(tool) {
				continue
			}
			routeSvc, proxyAvailable := firstRouteService(b.Routes, env.Name, tool)
			item := DatabaseItem{
				Environment:    env.Name,
				Namespace:      svc.Namespace,
				Kind:           svc.Kind,
				ServiceName:    svc.Name,
				Port:           firstServicePort(svc),
				ProxyAvailable: proxyAvailable,
			}
			if proxyAvailable {
				item.AdminUIServiceName = routeSvc.Name
				item.AdminUIRoute = routeForTool(tool, env.Name)
			}
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Environment == items[j].Environment {
			if items[i].Kind == items[j].Kind {
				return items[i].ServiceName < items[j].ServiceName
			}
			return items[i].Kind < items[j].Kind
		}
		return items[i].Environment < items[j].Environment
	})
	return items
}

func (b Builder) Queues() []QueueItem {
	items := make([]QueueItem, 0)
	for _, env := range b.Environments {
		for _, svc := range b.ServicesByEnvironment[env.Name] {
			if svc.Kind != environment.ServiceKindRabbitMQ || !b.allowed("rabbitmq") {
				continue
			}
			routeSvc, managementAvailable := firstRouteService(b.Routes, env.Name, "rabbitmq")
			item := QueueItem{
				Environment:         env.Name,
				Namespace:           svc.Namespace,
				Kind:                svc.Kind,
				ServiceName:         svc.Name,
				Port:                firstServicePort(svc),
				ManagementAvailable: managementAvailable,
			}
			if managementAvailable {
				item.ManagementRoute = routeForTool("rabbitmq", env.Name)
				_ = routeSvc
			}
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Environment == items[j].Environment {
			return items[i].ServiceName < items[j].ServiceName
		}
		return items[i].Environment < items[j].Environment
	})
	return items
}

func (b Builder) Services() []ServiceItem {
	items := make([]ServiceItem, 0)
	for _, env := range b.Environments {
		for _, svc := range b.ServicesByEnvironment[env.Name] {
			if !b.allowed(toolForKind(svc.Kind)) {
				continue
			}
			items = append(items, ServiceItem{
				Environment: env.Name,
				Namespace:   svc.Namespace,
				Kind:        svc.Kind,
				ServiceName: svc.Name,
				ClusterIP:   svc.ClusterIP,
				Ports:       append([]environment.ServicePort(nil), svc.Ports...),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Environment == items[j].Environment {
			return items[i].ServiceName < items[j].ServiceName
		}
		return items[i].Environment < items[j].Environment
	})
	return items
}

func (b Builder) allowed(tool string) bool {
	if b.CanUseTool == nil {
		return true
	}
	return b.CanUseTool(tool)
}

func isDatabaseKind(kind environment.ServiceKind) bool {
	switch kind {
	case environment.ServiceKindMySQL, environment.ServiceKindMongoDB, environment.ServiceKindRedis, environment.ServiceKindPostgres, environment.ServiceKindMemcache:
		return true
	default:
		return false
	}
}

func toolForKind(kind environment.ServiceKind) string {
	return string(kind)
}

func firstRouteService(routes map[string]map[string][]environment.Service, envName, tool string) (environment.Service, bool) {
	services := routes[envName][tool]
	if len(services) == 0 {
		return environment.Service{}, false
	}
	return services[0], true
}

func firstRoutePort(service environment.Service) int32 {
	if len(service.Ports) == 0 {
		return 0
	}
	for _, port := range service.Ports {
		if strings.EqualFold(port.Protocol, "TCP") {
			return port.Port
		}
	}
	return service.Ports[0].Port
}

func firstServicePort(service environment.Service) int32 {
	return firstRoutePort(service)
}

func schemeForPort(port int32) string {
	if port == 443 || port == 8443 {
		return "https"
	}
	return "http"
}

func routeForTool(tool, envName string) string {
	// All tools use /proxy/{tool}/{env} so that checkProxyRoute's apiUrl() call
	// resolves to /api/proxy/{tool}/{env}, a registered Go gateway route.
	return fmt.Sprintf("/proxy/%s/%s", tool, envName)
}
