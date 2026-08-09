package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	rbacconfig "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/rbac"
	"github.com/gorilla/sessions"
	"go.uber.org/zap"
)

func TestBaseSessionOptionsUseLaxSameSiteForOAuthRedirect(t *testing.T) {
	manager := &Manager{
		cfg: Config{
			CookieSecure: true,
		},
		sessionTTL: time.Hour,
	}

	options := manager.baseSessionOptions()

	if !options.Secure {
		t.Fatal("expected secure cookie when cookie_secure is enabled")
	}
	if options.SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected SameSite=Lax for OAuth callback compatibility, got %v", options.SameSite)
	}
}

func TestCanReadEnvironmentUsesConfiguredOwnershipLabel(t *testing.T) {
	manager := &Manager{
		ownershipKey: "envpilot.io/owner",
		rbacFile: &rbacconfig.Config{
			OwnershipLabelKey: "envpilot.io/owner",
		},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"payments"},
	}

	if !manager.CanReadEnvironment(user, map[string]string{"envpilot.io/owner": "payments"}) {
		t.Fatal("expected user to read environment owned by matching team")
	}
	if manager.CanReadEnvironment(user, map[string]string{"envpilot.io/owner": "platform"}) {
		t.Fatal("expected user to be denied for non-matching team")
	}
}

func TestCanReadEnvironmentSupportsOwnerLabelForPlatformTeam(t *testing.T) {
	manager := &Manager{
		ownershipKey: "owner",
		rbacFile: &rbacconfig.Config{
			OwnershipLabelKey: "owner",
		},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
	}

	if !manager.CanReadEnvironment(user, map[string]string{"owner": "platform"}) {
		t.Fatal("expected user to read environment with matching owner label")
	}
	if manager.CanReadEnvironment(user, map[string]string{"owner": "payments"}) {
		t.Fatal("expected user to be denied for non-matching owner label")
	}
	if manager.CanReadEnvironment(user, map[string]string{"envpilot.io/team": "platform"}) {
		t.Fatal("expected configured owner label to be authoritative")
	}
}

func TestCanReadEnvironmentAllowsViewAllRole(t *testing.T) {
	manager := &Manager{ownershipKey: "envpilot.io/team"}
	user := &User{
		Role:    "platform-admin",
		Teams:   []string{"payments"},
		ViewAll: true,
	}

	if !manager.CanReadEnvironment(user, map[string]string{"envpilot.io/team": "platform"}) {
		t.Fatal("expected canViewAllEnvironments user to read all environments")
	}
}

func TestCanAccessToolUsesResolvedAllowedTools(t *testing.T) {
	manager := &Manager{
		rbacFile: &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Tools: []string{"mysql", "logs"},
	}

	if !manager.CanAccessTool(user, "read", "mysql") {
		t.Fatal("expected mysql to be allowed")
	}
	if !manager.CanAccessTool(user, "read", "logs") {
		t.Fatal("expected logs to be allowed")
	}
	if manager.CanAccessTool(user, "read", "mongodb") {
		t.Fatal("expected mongodb to be denied")
	}
}

func TestCanLaunchProxyAllowsDeveloperInOwnerTeam(t *testing.T) {
	manager := &Manager{
		ownershipKey: "envpilot.io/team",
		rbacFile:     &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
		Tools: []string{"mongodb"},
	}

	decision := manager.CanLaunchProxy(user, map[string]string{"envpilot.io/team": "platform"}, "mongodb")
	if !decision.Allowed {
		t.Fatalf("expected proxy launch to be allowed, got %#v", decision)
	}
}

func TestCanLaunchProxyAllowsLegacyDeveloperInOwnerTeam(t *testing.T) {
	manager := &Manager{
		ownershipKey: "envpilot.io/team",
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
	}

	decision := manager.CanLaunchProxy(user, map[string]string{"envpilot.io/team": "platform"}, "mongodb")
	if !decision.Allowed {
		t.Fatalf("expected legacy developer proxy launch to be allowed, got %#v", decision)
	}
}

func TestCanLaunchProxyDeniesDeveloperOutsideOwnerTeam(t *testing.T) {
	manager := &Manager{
		ownershipKey: "envpilot.io/team",
		rbacFile:     &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"dot"},
		Tools: []string{"mongodb"},
	}

	decision := manager.CanLaunchProxy(user, map[string]string{"envpilot.io/team": "platform"}, "mongodb")
	if decision.Allowed {
		t.Fatalf("expected proxy launch to be denied")
	}
	if decision.RequiredTeam != "platform" {
		t.Fatalf("expected required team platform, got %#v", decision)
	}
	if len(decision.UserTeams) != 1 || decision.UserTeams[0] != "dot" {
		t.Fatalf("expected user teams in decision, got %#v", decision.UserTeams)
	}
	if decision.UserRole != "developer" {
		t.Fatalf("expected userRole developer in decision, got %q", decision.UserRole)
	}
}

func TestCanLaunchProxyDecisionIncludesUserRole(t *testing.T) {
	manager := &Manager{ownershipKey: "envpilot.io/team"}
	user := &User{Role: "developer", Teams: []string{"platform"}}

	decision := manager.CanLaunchProxy(user, map[string]string{"envpilot.io/team": "platform"}, "mongodb")
	if !decision.Allowed {
		t.Fatalf("expected allowed, got %#v", decision)
	}
	if decision.UserRole != "developer" {
		t.Fatalf("expected userRole developer in allowed decision, got %q", decision.UserRole)
	}
}

func TestCanLaunchProxyDeniesForbiddenTool(t *testing.T) {
	manager := &Manager{
		ownershipKey: "envpilot.io/team",
		rbacFile:     &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
		Tools: []string{"mysql"},
	}

	decision := manager.CanLaunchProxy(user, map[string]string{"envpilot.io/team": "platform"}, "mongodb")
	if decision.Allowed {
		t.Fatalf("expected proxy launch to be denied for missing tool")
	}
	if decision.RequiredTeam != "platform" {
		t.Fatalf("expected required team to be preserved, got %#v", decision)
	}
}

func TestCanAccessLogsAllowsDeveloperInOwnerTeam(t *testing.T) {
	manager := &Manager{
		ownershipKey: "owner",
		rbacFile: &rbacconfig.Config{
			OwnershipLabelKey: "owner",
		},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
		Tools: []string{"mysql"},
	}

	decision := manager.CanAccessLogs(user, map[string]string{"owner": "platform"})
	if !decision.Allowed {
		t.Fatalf("expected developer in owner team to read logs, got %#v", decision)
	}
}

func TestCanAccessLogsDeniesDeveloperOutsideOwnerTeam(t *testing.T) {
	manager := &Manager{
		ownershipKey: "owner",
		rbacFile: &rbacconfig.Config{
			OwnershipLabelKey: "owner",
		},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"dot"},
		Tools: []string{"logs"},
	}

	decision := manager.CanAccessLogs(user, map[string]string{"owner": "platform"})
	if decision.Allowed {
		t.Fatal("expected developer outside owner team to be denied")
	}
	if decision.RequiredTeam != "platform" {
		t.Fatalf("expected required team platform, got %#v", decision)
	}
	if len(decision.UserTeams) != 1 || decision.UserTeams[0] != "dot" {
		t.Fatalf("expected user teams in decision, got %#v", decision.UserTeams)
	}
	if decision.Reason == "" {
		t.Fatalf("expected denial reason, got %#v", decision)
	}
}

func TestCanAccessLogsAllowsAdminForAnyNamespace(t *testing.T) {
	manager := &Manager{ownershipKey: "owner"}
	user := &User{
		Role:  "admin",
		Teams: []string{"dot"},
	}

	decision := manager.CanAccessLogs(user, map[string]string{"owner": "platform"})
	if !decision.Allowed {
		t.Fatalf("expected admin to read logs in any namespace, got %#v", decision)
	}
}

func TestCanAccessLogsDeniesAnonymousUser(t *testing.T) {
	manager := &Manager{ownershipKey: "owner"}

	decision := manager.CanAccessLogs(nil, map[string]string{"owner": "platform"})
	if decision.Allowed {
		t.Fatal("expected anonymous user to be denied")
	}
	if decision.Reason != "authentication required" {
		t.Fatalf("expected authentication reason, got %#v", decision)
	}
}

func TestCanAccessLogsDeniesMissingOwnerLabel(t *testing.T) {
	manager := &Manager{ownershipKey: "owner"}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
	}

	decision := manager.CanAccessLogs(user, map[string]string{})
	if decision.Allowed {
		t.Fatal("expected missing owner label to be denied")
	}
	if decision.Reason == "" {
		t.Fatalf("expected missing owner label reason, got %#v", decision)
	}
}

func TestPermissionsForDeveloperExposeLogsReadEvenWhenToolsOmitLogs(t *testing.T) {
	manager := &Manager{
		rbacFile: &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
		Tools: []string{"mysql"},
	}

	permissions := manager.permissionsForUser(user)
	if !permissions["logs"].Read {
		t.Fatalf("expected developer permissions to expose logs read access, got %#v", permissions["logs"])
	}
	if permissions["logs"].Launch {
		t.Fatalf("expected logs launch to remain disabled, got %#v", permissions["logs"])
	}
}

func TestFileRBACWithNoAllowedToolsDeniesToolAccess(t *testing.T) {
	manager := &Manager{
		rbacFile: &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Tools: nil,
	}

	if manager.CanAccessTool(user, "read", "mysql") {
		t.Fatal("expected file RBAC user with no allowed tools to be denied mysql")
	}
	if !manager.CanAccessTool(user, "read") {
		t.Fatal("expected non-tool read checks to remain allowed")
	}
}

func TestRBACMeHandlerResponseShape(t *testing.T) {
	manager := &Manager{
		logger:       zap.NewNop(),
		store:        sessions.NewCookieStore([]byte("0123456789abcdef0123456789abcdef")),
		ownershipKey: "envpilot.io/owner",
		rbacEnabled:  true,
	}

	request := httptest.NewRequest(http.MethodGet, "/api/rbac/me", nil)
	recorder := httptest.NewRecorder()
	session, err := manager.store.Get(request, sessionName)
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	session.Values[sessionEmailKey] = "user@example.com"
	session.Values[sessionNameKey] = "Test User"
	session.Values[sessionAllowedKey] = true
	session.Values[sessionExpiresKey] = time.Now().Add(time.Hour).Unix()
	session.Values[sessionRoleKey] = "developer"
	session.Values[sessionRolesKey] = []string{"developer", "readonly"}
	session.Values[sessionTeamKey] = []string{"payments", "support"}
	if err := session.Save(request, recorder); err != nil {
		t.Fatalf("failed to save session: %v", err)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/rbac/me", nil)
	for _, cookie := range recorder.Result().Cookies() {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()

	manager.RBACMeHandler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", response.Code, response.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}

	expectedKeys := map[string]struct{}{
		"email":             {},
		"teams":             {},
		"roles":             {},
		"ownershipLabelKey": {},
	}
	if len(body) != len(expectedKeys) {
		t.Fatalf("expected only self diagnostics keys, got %#v", body)
	}
	for key := range expectedKeys {
		if _, ok := body[key]; !ok {
			t.Fatalf("expected response key %q, got %#v", key, body)
		}
	}
	if body["email"] != "user@example.com" {
		t.Fatalf("unexpected email: %#v", body["email"])
	}
	if body["ownershipLabelKey"] != "envpilot.io/owner" {
		t.Fatalf("unexpected ownershipLabelKey: %#v", body["ownershipLabelKey"])
	}
}

func TestCurrentUserWithRoleRefreshesFileRBACFromCurrentConfig(t *testing.T) {
	manager := &Manager{
		logger:       zap.NewNop(),
		store:        sessions.NewCookieStore([]byte("0123456789abcdef0123456789abcdef")),
		ownershipKey: "envpilot.io/team",
		rbacEnabled:  true,
		rbacFile: &rbacconfig.Config{
			OwnershipLabelKey: "envpilot.io/team",
			Roles: map[string]rbacconfig.Role{
				"admin": {
					CanViewAllEnvironments: true,
					AllowedTools:           []string{"mysql", "mongodb", "rabbitmq"},
				},
			},
			Teams: map[string]rbacconfig.Team{
				"platform": {
					Role:    "admin",
					Members: []string{"alexandr@example.net"},
				},
			},
		},
	}

	request := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	recorder := httptest.NewRecorder()
	session, err := manager.store.Get(request, sessionName)
	if err != nil {
		t.Fatalf("failed to create session: %v", err)
	}
	session.Values[sessionEmailKey] = "alexandr@example.net"
	session.Values[sessionNameKey] = "Alexandr"
	session.Values[sessionAllowedKey] = true
	session.Values[sessionExpiresKey] = time.Now().Add(time.Hour).Unix()
	session.Values[sessionRoleKey] = "developer"
	session.Values[sessionRolesKey] = []string{"developer"}
	session.Values[sessionTeamKey] = []string{"dot"}
	session.Values[sessionToolsKey] = []string{"mongodb"}
	if err := session.Save(request, recorder); err != nil {
		t.Fatalf("failed to save session: %v", err)
	}

	request = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	for _, cookie := range recorder.Result().Cookies() {
		request.AddCookie(cookie)
	}

	user, ok := manager.currentUserWithRole(request)
	if !ok {
		t.Fatal("expected current user")
	}
	if user.Role != "admin" {
		t.Fatalf("expected role refreshed to admin, got %q", user.Role)
	}
	if len(user.Teams) != 1 || user.Teams[0] != "platform" {
		t.Fatalf("expected teams refreshed to platform, got %#v", user.Teams)
	}
	if !user.ViewAll {
		t.Fatal("expected canViewAllEnvironments from current RBAC config")
	}
	if !contains(user.Tools, "rabbitmq") {
		t.Fatalf("expected tools refreshed from current RBAC config, got %#v", user.Tools)
	}
}

func TestNormalizedProviderConfigsParsesProvidersJSON(t *testing.T) {
	configs, err := normalizedProviderConfigs(Config{
		DefaultProvider: "google",
		ProvidersJSON: `{
			"google": {
				"name": "Google",
				"type": "oidc",
				"issuer_url": "https://accounts.google.com",
				"client_id": "google-client",
				"client_secret": "google-secret",
				"redirect_url": "https://portal.example.com/api/auth/callback"
			},
			"github": {
				"name": "GitHub",
				"type": "github",
				"client_id": "github-client",
				"client_secret": "github-secret",
				"redirect_url": "https://portal.example.com/api/auth/callback"
			}
		}`,
	})
	if err != nil {
		t.Fatalf("expected providers_json to parse: %v", err)
	}
	if len(configs) != 2 {
		t.Fatalf("expected 2 providers, got %d", len(configs))
	}
	if configs["github"].Type != "github" {
		t.Fatalf("expected github provider type, got %#v", configs["github"])
	}
}

func TestProvidersHandlerReturnsConfiguredProviders(t *testing.T) {
	manager := &Manager{
		providers: map[string]*oidcProvider{
			"google": {Name: "Google"},
			"github": {Name: "GitHub"},
		},
		providerCatalog: map[string]authProviderResponse{
			"google": {Name: "google", DisplayName: "Google", Enabled: true},
			"github": {Name: "github", DisplayName: "GitHub", Default: true, Enabled: true},
		},
		defaultProvider: "github",
	}

	request := httptest.NewRequest(http.MethodGet, "/api/auth/providers", nil)
	response := httptest.NewRecorder()

	manager.ProvidersHandler().ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", response.Code)
	}

	var body struct {
		DefaultProvider string `json:"defaultProvider"`
		Providers       []struct {
			Name        string `json:"name"`
			DisplayName string `json:"displayName"`
			Default     bool   `json:"default"`
			Enabled     bool   `json:"enabled"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if body.DefaultProvider != "github" {
		t.Fatalf("unexpected default provider: %s", body.DefaultProvider)
	}
	if len(body.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %#v", body.Providers)
	}
	if body.Providers[0].Name != "github" || !body.Providers[0].Default {
		t.Fatalf("expected sorted github default first, got %#v", body.Providers)
	}
}

func TestProviderCatalogIncludesIncompleteProvidersAsDisabled(t *testing.T) {
	active := map[string]*oidcProvider{
		"google": {Name: "Google"},
	}
	catalog, err := buildProviderCatalog(Config{
		DefaultProvider: "google",
		Providers: map[string]OIDCProviderConfig{
			"google": {
				Name:         "Google",
				Type:         "oidc",
				IssuerURL:    "https://accounts.google.com",
				ClientID:     "google-client",
				ClientSecret: "google-secret",
				RedirectURL:  "https://portal.example.com/api/auth/callback",
			},
			"github": {
				Name:        "GitHub",
				Type:        "github",
				RedirectURL: "https://portal.example.com/api/auth/callback",
			},
		},
	}, active, "google")
	if err != nil {
		t.Fatalf("expected catalog build to pass: %v", err)
	}
	if !catalog["google"].Enabled {
		t.Fatalf("expected google to be enabled: %#v", catalog["google"])
	}
	if catalog["github"].Enabled {
		t.Fatalf("expected incomplete github to be disabled: %#v", catalog["github"])
	}
}

func TestBuildOIDCProvidersSkipsIncompleteNonDefaultProviders(t *testing.T) {
	providers, defaultProvider, err := buildOIDCProviders(t.Context(), Config{
		DefaultProvider: "github",
		Providers: map[string]OIDCProviderConfig{
			"github": {
				Type:         "github",
				ClientID:     "github-client",
				ClientSecret: "github-secret",
				RedirectURL:  "https://portal.example.com/api/auth/callback",
			},
			"gitlab": {
				Type:        "oidc",
				IssuerURL:   "https://gitlab.com",
				RedirectURL: "https://portal.example.com/api/auth/callback",
			},
		},
	})
	if err != nil {
		t.Fatalf("expected incomplete non-default provider to be skipped: %v", err)
	}
	if defaultProvider != "github" {
		t.Fatalf("unexpected default provider: %s", defaultProvider)
	}
	if len(providers) != 1 {
		t.Fatalf("expected one complete provider, got %#v", providers)
	}
	if _, ok := providers["github"]; !ok {
		t.Fatalf("expected github provider to be configured")
	}
}

// Regression test: tools not in the legacy hardcoded set (redis, postgresql) must
// appear in the permissions response when the RBAC file grants them.
func TestPermissionsForUserIncludesNonLegacyTools(t *testing.T) {
	manager := &Manager{
		rbacFile: &rbacconfig.Config{},
	}
	user := &User{
		Role:  "admin",
		Teams: []string{"platform"},
		Tools: []string{"mysql", "mongodb", "rabbitmq", "redis", "admin-ui", "logs", "postgresql"},
	}

	permissions := manager.permissionsForUser(user)

	for _, tool := range []string{"redis", "postgresql"} {
		p, ok := permissions[tool]
		if !ok {
			t.Errorf("expected tool %q to be present in permissions, but it was missing", tool)
			continue
		}
		if !p.Read {
			t.Errorf("expected %q.Read=true, got %v", tool, p)
		}
		if !p.Launch {
			t.Errorf("expected %q.Launch=true, got %v", tool, p)
		}
	}
}

// Regression test: tools in the legacy set that the user does NOT have must be denied.
func TestPermissionsForUserDeniesToolsNotInUserTools(t *testing.T) {
	manager := &Manager{
		rbacFile: &rbacconfig.Config{},
	}
	user := &User{
		Role:  "developer",
		Teams: []string{"platform"},
		Tools: []string{"mysql"}, // only mysql granted
	}

	permissions := manager.permissionsForUser(user)

	for _, tool := range []string{"mongodb", "rabbitmq", "admin-ui", "redis", "postgresql"} {
		p := permissions[tool]
		if p.Read || p.Launch {
			t.Errorf("expected tool %q to be denied (Read=false, Launch=false), got %v", tool, p)
		}
	}

	// mysql must be allowed
	if !permissions["mysql"].Read || !permissions["mysql"].Launch {
		t.Errorf("expected mysql to be allowed, got %v", permissions["mysql"])
	}
}
