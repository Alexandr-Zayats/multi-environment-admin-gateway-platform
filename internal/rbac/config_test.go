package rbac

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validConfig() Config {
	return Config{
		OwnershipLabelKey: "envpilot.io/team",
		Roles: map[string]Role{
			"admin": {
				CanViewAllEnvironments: true,
				AllowedTools:           []string{ToolMySQL, ToolMongoDB, ToolRabbitMQ, ToolAdminUI, ToolLogs},
			},
			"developer": {
				CanViewAllEnvironments: false,
				AllowedTools:           []string{ToolMySQL, ToolMongoDB},
			},
		},
		Teams: map[string]Team{
			"platform": {
				Role:    "admin",
				Members: []string{"admin@example.com"},
			},
		},
	}
}

func TestValidateRejectsMissingRole(t *testing.T) {
	cfg := validConfig()
	cfg.Teams["platform"] = Team{Role: "missing"}

	err := cfg.Validate(KnownTools())
	if err == nil || !strings.Contains(err.Error(), `role "missing" is not defined`) {
		t.Fatalf("expected missing role validation error, got %v", err)
	}
}

func TestValidateRejectsEmptyOwnershipLabel(t *testing.T) {
	cfg := validConfig()
	cfg.OwnershipLabelKey = " "

	err := cfg.Validate(KnownTools())
	if err == nil || !strings.Contains(err.Error(), "ownershipLabelKey") {
		t.Fatalf("expected empty ownership label validation error, got %v", err)
	}
}

func TestValidateRejectsUnknownTool(t *testing.T) {
	cfg := validConfig()
	cfg.Roles["developer"] = Role{AllowedTools: []string{"shell"}}

	err := cfg.Validate(KnownTools())
	if err == nil || !strings.Contains(err.Error(), `unknown tool "shell"`) {
		t.Fatalf("expected unknown tool validation error, got %v", err)
	}
}

func TestKnownTools_IncludesPostgreSQL(t *testing.T) {
	tools := KnownTools()
	if _, ok := tools[ToolPostgreSQL]; !ok {
		t.Fatal("KnownTools() must include ToolPostgreSQL")
	}
}

func TestValidate_AdminWithPostgreSQL(t *testing.T) {
	cfg := Config{
		OwnershipLabelKey: "envpilot.io/team",
		Roles: map[string]Role{
			"admin": {AllowedTools: []string{ToolPostgreSQL}},
		},
		Teams: map[string]Team{
			"platform": {Role: "admin"},
		},
	}

	if err := cfg.Validate(KnownTools()); err != nil {
		t.Fatalf("unexpected validation error: %v", err)
	}
}

func TestLoadFileStrictRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rbac.yaml")
	if err := os.WriteFile(path, []byte(`
ownershipLabelKey: envpilot.io/team
roles:
  admin:
    canViewAllEnvironments: true
    allowedTools:
      - mysql
    extra: nope
teams:
  platform:
    role: admin
    members: []
    googleGroups: []
`), 0o600); err != nil {
		t.Fatal(err)
	}

	_, err := LoadFile(path, LoadOptions{Strict: true})
	if err == nil || !strings.Contains(err.Error(), "field extra not found") {
		t.Fatalf("expected strict unknown key error, got %v", err)
	}
}

func TestResolveIdentityMapsMemberEmailToTeam(t *testing.T) {
	cfg := validConfig()
	cfg.Teams["payments"] = Team{
		Role:    "developer",
		Members: []string{"User@Example.com"},
	}

	resolved := cfg.ResolveIdentity(Identity{Email: "user@example.com"})

	if len(resolved.Teams) != 1 || resolved.Teams[0] != "payments" {
		t.Fatalf("expected payments team, got %#v", resolved.Teams)
	}
	if len(resolved.Roles) != 1 || resolved.Roles[0] != "developer" {
		t.Fatalf("expected developer role, got %#v", resolved.Roles)
	}
}

func TestResolveIdentityMapsGoogleGroupClaimToTeam(t *testing.T) {
	cfg := validConfig()
	cfg.Teams["platform"] = Team{
		Role:         "admin",
		GoogleGroups: []string{"platform-admins@example.com"},
	}

	resolved := cfg.ResolveIdentity(Identity{
		Email: "user@example.com",
		Claims: map[string]any{
			"groups": []any{"platform-admins@example.com"},
		},
	})

	if len(resolved.Teams) != 1 || resolved.Teams[0] != "platform" {
		t.Fatalf("expected platform team, got %#v", resolved.Teams)
	}
	if len(resolved.Roles) != 1 || resolved.Roles[0] != "admin" {
		t.Fatalf("expected admin role, got %#v", resolved.Roles)
	}
}

func TestResolveIdentityMapsDomainEntryToTeam(t *testing.T) {
	cfg := validConfig()
	cfg.Roles["readonly"] = Role{
		CanViewAllEnvironments: true,
		AllowedTools:           []string{ToolLogs},
	}
	cfg.Teams["example-org-users"] = Team{
		Role:         "readonly",
		GoogleGroups: []string{"example.com"},
	}

	resolved := cfg.ResolveIdentity(Identity{Email: "alex@example.com"})

	if len(resolved.Teams) != 1 || resolved.Teams[0] != "example-org-users" {
		t.Fatalf("expected example-org-users team, got %#v", resolved.Teams)
	}
	if len(resolved.Roles) != 1 || resolved.Roles[0] != "readonly" {
		t.Fatalf("expected readonly role, got %#v", resolved.Roles)
	}
	if !resolved.CanViewAllEnvironments {
		t.Fatal("expected domain baseline role to view environments")
	}
}

func TestResolveIdentityUnionsMultipleTeamsRolesAndTools(t *testing.T) {
	cfg := validConfig()
	cfg.Roles["readonly"] = Role{
		CanViewAllEnvironments: false,
		AllowedTools:           []string{ToolLogs},
	}
	cfg.Teams = map[string]Team{
		"payments": {
			Role:    "developer",
			Members: []string{"user@example.com"},
		},
		"platform": {
			Role:         "admin",
			GoogleGroups: []string{"platform-admins@example.com"},
		},
		"support": {
			Role:         "readonly",
			GoogleGroups: []string{"support@example.com"},
		},
	}

	resolved := cfg.ResolveIdentity(Identity{
		Email: "USER@example.com",
		Claims: map[string]any{
			"groups": []string{"platform-admins@example.com", "support@example.com"},
		},
	})

	if got := strings.Join(resolved.Teams, ","); got != "payments,platform,support" {
		t.Fatalf("unexpected teams: %s", got)
	}
	if got := strings.Join(resolved.Roles, ","); got != "admin,developer,readonly" {
		t.Fatalf("unexpected roles: %s", got)
	}
	if !resolved.CanViewAllEnvironments {
		t.Fatalf("expected canViewAllEnvironments union to be true")
	}
	tools := strings.Join(resolved.AllowedTools, ",")
	for _, expected := range []string{ToolMySQL, ToolMongoDB, ToolRabbitMQ, ToolAdminUI, ToolLogs} {
		if !strings.Contains(tools, expected) {
			t.Fatalf("expected tool %s in union, got %s", expected, tools)
		}
	}
}
