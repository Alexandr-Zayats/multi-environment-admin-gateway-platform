package rbac

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	ToolMySQL      = "mysql"
	ToolMongoDB    = "mongodb"
	ToolRabbitMQ   = "rabbitmq"
	ToolRedis      = "redis"
	ToolAdminUI    = "admin-ui"
	ToolLogs       = "logs"
	ToolPostgreSQL = "postgresql"
)

type Config struct {
	OwnershipLabelKey string          `yaml:"ownershipLabelKey"`
	Roles             map[string]Role `yaml:"roles"`
	Teams             map[string]Team `yaml:"teams"`
}

type Role struct {
	CanViewAllEnvironments bool     `yaml:"canViewAllEnvironments"`
	AllowedTools           []string `yaml:"allowedTools"`
}

type Team struct {
	Role         string   `yaml:"role"`
	Members      []string `yaml:"members"`
	GoogleGroups []string `yaml:"googleGroups"`
}

type LoadOptions struct {
	Strict bool
}

type Identity struct {
	Email  string
	Claims map[string]any
}

type IdentityResolution struct {
	Email                  string
	Teams                  []string
	Roles                  []string
	AllowedTools           []string
	CanViewAllEnvironments bool
}

func KnownTools() map[string]struct{} {
	return map[string]struct{}{
		ToolMySQL:      {},
		ToolMongoDB:    {},
		ToolRabbitMQ:   {},
		ToolRedis:      {},
		ToolAdminUI:    {},
		ToolLogs:       {},
		ToolPostgreSQL: {},
	}
}

func (c Config) ResolveIdentity(identity Identity) IdentityResolution {
	email := normalizeEmail(identity.Email)
	claimGroups := stringSet(groupsFromClaims(identity.Claims))
	teams := map[string]struct{}{}
	roles := map[string]struct{}{}
	allowedTools := map[string]struct{}{}
	canViewAll := false

	for teamName, team := range c.Teams {
		if teamMatchesIdentity(team, email, claimGroups) {
			normalizedTeam := strings.ToLower(strings.TrimSpace(teamName))
			if normalizedTeam != "" {
				teams[normalizedTeam] = struct{}{}
			}
			roleName := strings.TrimSpace(team.Role)
			if roleName != "" {
				roles[roleName] = struct{}{}
				role, ok := c.Roles[roleName]
				if ok {
					if role.CanViewAllEnvironments {
						canViewAll = true
					}
					for _, tool := range role.AllowedTools {
						tool = strings.TrimSpace(tool)
						if tool != "" {
							allowedTools[tool] = struct{}{}
						}
					}
				}
			}
		}
	}

	return IdentityResolution{
		Email:                  email,
		Teams:                  sortedKeys(teams),
		Roles:                  sortedKeys(roles),
		AllowedTools:           sortedKeys(allowedTools),
		CanViewAllEnvironments: canViewAll,
	}
}

func teamMatchesIdentity(team Team, email string, claimGroups map[string]struct{}) bool {
	for _, member := range team.Members {
		if normalizeEmail(member) == email && email != "" {
			return true
		}
	}
	for _, group := range team.GoogleGroups {
		normalizedGroup := normalizeEmail(group)
		if _, ok := claimGroups[normalizedGroup]; ok {
			return true
		}
		if normalizedGroup != "" && !strings.Contains(normalizedGroup, "@") && strings.HasSuffix(email, "@"+normalizedGroup) {
			return true
		}
	}
	return false
}

func groupsFromClaims(claims map[string]any) []string {
	raw, ok := claims["groups"]
	if !ok {
		return nil
	}

	switch groups := raw.(type) {
	case []string:
		return groups
	case []any:
		values := make([]string, 0, len(groups))
		for _, item := range groups {
			if value, ok := item.(string); ok {
				values = append(values, value)
			}
		}
		return values
	case string:
		return []string{groups}
	default:
		return nil
	}
}

func stringSet(values []string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = normalizeEmail(value)
		if value != "" {
			result[value] = struct{}{}
		}
	}
	return result
}

func normalizeEmail(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func sortedKeys(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	sort.Strings(result)
	return result
}

func LoadFile(path string, options LoadOptions) (*Config, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, fmt.Errorf("rbac config path is required")
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open rbac config file %q: %w", path, err)
	}
	defer file.Close() //nolint:errcheck

	var cfg Config
	decoder := yaml.NewDecoder(file)
	decoder.KnownFields(options.Strict)
	if err := decoder.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("parse rbac config file %q: %w", path, err)
	}
	if err := cfg.Validate(KnownTools()); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c Config) Validate(knownTools map[string]struct{}) error {
	if strings.TrimSpace(c.OwnershipLabelKey) == "" {
		return fmt.Errorf("rbac.ownershipLabelKey must be non-empty")
	}
	if len(c.Roles) == 0 {
		return fmt.Errorf("rbac.roles must define at least one role")
	}

	for roleName, role := range c.Roles {
		roleName = strings.TrimSpace(roleName)
		if roleName == "" {
			return fmt.Errorf("rbac.roles contains an empty role name")
		}
		for _, rawTool := range role.AllowedTools {
			tool := strings.TrimSpace(rawTool)
			if tool == "" {
				return fmt.Errorf("rbac.roles[%s].allowedTools contains an empty tool", roleName)
			}
			if _, ok := knownTools[tool]; !ok {
				return fmt.Errorf("rbac.roles[%s].allowedTools contains unknown tool %q", roleName, tool)
			}
		}
	}

	for teamName, team := range c.Teams {
		teamName = strings.TrimSpace(teamName)
		if teamName == "" {
			return fmt.Errorf("rbac.teams contains an empty team name")
		}
		role := strings.TrimSpace(team.Role)
		if role == "" {
			return fmt.Errorf("rbac.teams[%s].role must be non-empty", teamName)
		}
		if _, ok := c.Roles[role]; !ok {
			return fmt.Errorf("rbac.teams[%s].role %q is not defined in rbac.roles", teamName, role)
		}
	}

	return nil
}

func (c Config) RoleNames() []string {
	roles := make([]string, 0, len(c.Roles))
	for role := range c.Roles {
		roles = append(roles, role)
	}
	sort.Strings(roles)
	return roles
}

func (c Config) TeamNames() []string {
	teams := make([]string, 0, len(c.Teams))
	for team := range c.Teams {
		teams = append(teams, team)
	}
	sort.Strings(teams)
	return teams
}
