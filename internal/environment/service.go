package environment

type ServiceKind string

const (
	ServiceKindMySQL    ServiceKind = "mysql"
	ServiceKindMongoDB  ServiceKind = "mongodb"
	ServiceKindRabbitMQ ServiceKind = "rabbitmq"
	ServiceKindRedis    ServiceKind = "redis"
	ServiceKindPostgres ServiceKind = "postgresql"
	ServiceKindMemcache ServiceKind = "memcached"
	ServiceKindAdminUI  ServiceKind = "admin"
)

const (
	ServiceToolLabel             = "envpilot.io/tool"
	ServiceKindLabel             = "envpilot.io/service-kind"
	ServiceEnvironmentLabel      = "envpilot.io/service-environment"
	ServiceProxyPortAnnotation   = "envpilot.io/proxy-port"
	ServiceProxySchemeAnnotation = "envpilot.io/proxy-scheme"
	ServiceDisplayNameAnnotation = "envpilot.io/display-name"
)

type ServicePort struct {
	Name       string `json:"name"`
	Protocol   string `json:"protocol"`
	Port       int32  `json:"port"`
	TargetPort string `json:"targetPort"`
	NodePort   int32  `json:"nodePort,omitempty"`
}

type Service struct {
	Name        string            `json:"name"`
	Kind        ServiceKind       `json:"kind"`
	Environment string            `json:"environment"`
	Namespace   string            `json:"namespace"`
	ClusterIP   string            `json:"clusterIP"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations,omitempty"`
	Ports       []ServicePort     `json:"ports"`
}

func ServiceKinds(services []Service) []string {
	kinds := make([]string, 0, len(services))
	for _, service := range services {
		kinds = append(kinds, string(service.Kind))
	}
	return kinds
}
