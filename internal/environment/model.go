package environment

import "time"

const (
	EnvironmentTeamLabel  = "envpilot.io/team"
	AdminUIDiscoveryLabel = "envpilot.io/admin-ui"
	AdminUIExposeLabel    = "envpilot.io/expose-admin"
	AdminUIServiceLabel   = "envpilot.io/admin-service"
	AdminUIPortLabel      = "envpilot.io/admin-port"
	AdminUIPathLabel      = "envpilot.io/admin-path"
)

type Environment struct {
	Name        string            `json:"name"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	CreatedAt   time.Time         `json:"createdAt"`
}

type HealthStatus string

const (
	HealthStatusHealthy     HealthStatus = "healthy"
	HealthStatusDegraded    HealthStatus = "degraded"
	HealthStatusFailed      HealthStatus = "failed"
	HealthStatusTerminating HealthStatus = "terminating"
)

type HealthComponent struct {
	Total    int      `json:"total"`
	Ready    int      `json:"ready"`
	Warnings []string `json:"warnings,omitempty"`
}

type EnvironmentHealth struct {
	Environment string                     `json:"environment"`
	Status      HealthStatus               `json:"status"`
	Message     string                     `json:"message"`
	Components  map[string]HealthComponent `json:"components"`
	UpdatedAt   time.Time                  `json:"updatedAt"`
}

type AdminUI struct {
	Name        string            `json:"name"`
	Environment string            `json:"environment"`
	Namespace   string            `json:"namespace"`
	ServiceName string            `json:"serviceName"`
	ClusterIP   string            `json:"clusterIP"`
	Port        int32             `json:"port"`
	Path        string            `json:"path"`
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
}

func TeamFromLabels(labels map[string]string) string {
	if labels == nil {
		return ""
	}

	return labels[EnvironmentTeamLabel]
}
