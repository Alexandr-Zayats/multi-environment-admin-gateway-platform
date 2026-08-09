package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/audit"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	rbacconfig "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/rbac"
	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gorilla/csrf"
	"github.com/gorilla/sessions"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/github"
)

const (
	SessionCookieName  = "gateway_auth"
	sessionName        = SessionCookieName
	sessionStateKey    = "oauth_state"
	sessionProviderKey = "oauth_provider"
	sessionEmailKey    = "user_email"
	sessionNameKey     = "user_name"
	sessionAvatarKey   = "user_avatar"
	sessionExpiresKey  = "user_expires_at"
	sessionAllowedKey  = "user_allowed"
	sessionRoleKey     = "user_role"
	sessionRolesKey    = "user_roles"
	sessionTeamKey     = "user_teams"
	sessionGroupsKey   = "user_groups"
	sessionToolsKey    = "user_tools"
	sessionViewAllKey  = "user_can_view_all"
)

const (
	roleAdmin     = "admin"
	roleDeveloper = "developer"
	roleReadOnly  = "readonly"
)

type Config struct {
	Enabled         bool                          `mapstructure:"enabled"`
	DefaultProvider string                        `mapstructure:"default_provider"`
	IssuerURL       string                        `mapstructure:"issuer_url"`
	ClientID        string                        `mapstructure:"client_id"`
	ClientSecret    string                        `mapstructure:"client_secret"`
	RedirectURL     string                        `mapstructure:"redirect_url"`
	Providers       map[string]OIDCProviderConfig `mapstructure:"providers"`
	ProvidersJSON   string                        `mapstructure:"providers_json"`
	CookieSecret    string                        `mapstructure:"cookie_secret"`
	CSRFSecret      string                        `mapstructure:"csrf_secret"`
	SessionTTL      string                        `mapstructure:"session_ttl"`
	AllowedDomains  []string                      `mapstructure:"allowed_domains"`
	CookieSecure    bool                          `mapstructure:"cookie_secure"`
	SuccessRedirect string                        `mapstructure:"success_redirect"`
	LogoutRedirect  string                        `mapstructure:"logout_redirect"`
	RBAC            RBACConfig                    `mapstructure:"rbac"`
	Audit           audit.Emitter
}

type OIDCProviderConfig struct {
	Name         string `mapstructure:"name" json:"name"`
	Type         string `mapstructure:"type" json:"type"`
	IssuerURL    string `mapstructure:"issuer_url" json:"issuer_url"`
	ClientID     string `mapstructure:"client_id" json:"client_id"`
	ClientSecret string `mapstructure:"client_secret" json:"client_secret"`
	RedirectURL  string `mapstructure:"redirect_url" json:"redirect_url"`
}

type RBACConfig struct {
	Enabled           bool       `mapstructure:"enabled"`
	DefaultRole       string     `mapstructure:"default_role"`
	OwnershipLabelKey string     `mapstructure:"ownership_label_key"`
	Users             []RBACUser `mapstructure:"users"`
	FileConfig        *rbacconfig.Config
}

type RBACUser struct {
	Email string   `mapstructure:"email"`
	Role  string   `mapstructure:"role"`
	Teams []string `mapstructure:"teams"`
}

type User struct {
	Email    string       `json:"email"`
	Name     string       `json:"name"`
	Avatar   string       `json:"avatar"`
	Role     string       `json:"role"`
	Roles    []string     `json:"roles,omitempty"`
	Teams    []string     `json:"teams"`
	Tools    []string     `json:"tools,omitempty"`
	ViewAll  bool         `json:"canViewAllEnvironments,omitempty"`
	Provider ProviderInfo `json:"provider"`
}

type Manager struct {
	cfg             Config
	logger          *zap.Logger
	store           sessions.Store
	providers       map[string]*oidcProvider
	providerCatalog map[string]authProviderResponse
	defaultProvider string
	sessionTTL      time.Duration
	csrfProtecter   func(http.Handler) http.Handler
	rbacUsers       map[string]rbacUser
	rbacEnabled     bool
	defaultRole     string
	rbacFile        *rbacconfig.Config
	ownershipKey    string
	audit           audit.Emitter
}

type oidcProvider struct {
	Name        string
	Type        string
	IssuerURL   string
	oauthConfig *oauth2.Config
	verifier    *oidc.IDTokenVerifier
}

type identityClaims struct {
	Email         string
	EmailVerified bool
	Name          string
	Picture       string
	Groups        []string
}

type authProviderResponse struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	Default     bool   `json:"default"`
	Enabled     bool   `json:"enabled"`
}

type rbacUser struct {
	role  string
	teams map[string]struct{}
}

type Permission struct {
	Email                  string                 `json:"email"`
	Role                   string                 `json:"role"`
	Roles                  []string               `json:"roles,omitempty"`
	Teams                  []string               `json:"teams"`
	OwnershipLabelKey      string                 `json:"ownershipLabelKey"`
	CanViewAllEnvironments bool                   `json:"canViewAllEnvironments"`
	Permissions            map[string]AccessLevel `json:"permissions"`
}

type RBACSelfDiagnostics struct {
	Email             string   `json:"email"`
	Teams             []string `json:"teams"`
	Roles             []string `json:"roles"`
	OwnershipLabelKey string   `json:"ownershipLabelKey"`
}

type AccessLevel struct {
	Read   bool `json:"read"`
	Launch bool `json:"launch"`
}

type AccessDecision struct {
	Allowed      bool     `json:"allowed"`
	Reason       string   `json:"reason,omitempty"`
	RequiredTeam string   `json:"requiredTeam,omitempty"`
	UserTeams    []string `json:"userTeams,omitempty"`
	UserRole     string   `json:"userRole,omitempty"`
}

const (
	actionRead   = "read"
	actionLaunch = "launch"
)

func New(ctx context.Context, logger *zap.Logger, cfg Config) (*Manager, error) {
	if !cfg.Enabled {
		return nil, nil
	}

	if cfg.CookieSecret == "" {
		return nil, fmt.Errorf("auth.cookie_secret is required")
	}
	if len(cfg.CookieSecret) < 32 {
		return nil, fmt.Errorf("auth.cookie_secret must be at least 32 bytes")
	}
	if cfg.CSRFSecret == "" {
		cfg.CSRFSecret = cfg.CookieSecret
	}
	if len(cfg.CSRFSecret) < 32 {
		return nil, fmt.Errorf("auth.csrf_secret must be at least 32 bytes")
	}

	sessionTTL, err := time.ParseDuration(cfg.SessionTTL)
	if err != nil {
		return nil, fmt.Errorf("invalid auth.session_ttl: %w", err)
	}
	if sessionTTL <= 0 {
		return nil, fmt.Errorf("auth.session_ttl must be positive")
	}
	rbacUsers, err := parseRBACUsers(cfg.RBAC)
	if err != nil {
		return nil, err
	}
	ownershipKey := strings.TrimSpace(cfg.RBAC.OwnershipLabelKey)
	if cfg.RBAC.FileConfig != nil {
		ownershipKey = strings.TrimSpace(cfg.RBAC.FileConfig.OwnershipLabelKey)
	}
	if ownershipKey == "" {
		ownershipKey = environment.EnvironmentTeamLabel
	}

	providers, defaultProvider, err := buildOIDCProviders(ctx, cfg)
	if err != nil {
		return nil, err
	}
	providerCatalog, err := buildProviderCatalog(cfg, providers, defaultProvider)
	if err != nil {
		return nil, err
	}

	manager := &Manager{
		cfg:             cfg,
		logger:          logger,
		store:           sessions.NewCookieStore([]byte(cfg.CookieSecret)),
		sessionTTL:      sessionTTL,
		rbacUsers:       rbacUsers,
		rbacEnabled:     cfg.RBAC.Enabled,
		defaultRole:     normalizeRole(cfg.RBAC.DefaultRole),
		rbacFile:        cfg.RBAC.FileConfig,
		ownershipKey:    ownershipKey,
		audit:           cfg.Audit,
		providers:       providers,
		providerCatalog: providerCatalog,
		defaultProvider: defaultProvider,
		csrfProtecter: csrf.Protect(
			[]byte(cfg.CSRFSecret),
			csrf.Secure(cfg.CookieSecure),
			csrf.Path("/"),
			csrf.MaxAge(int(sessionTTL.Seconds())),
		),
	}

	return manager, nil
}

func buildOIDCProviders(ctx context.Context, cfg Config) (map[string]*oidcProvider, string, error) {
	providerConfigs, err := normalizedProviderConfigs(cfg)
	if err != nil {
		return nil, "", err
	}
	if len(providerConfigs) == 0 {
		return nil, "", fmt.Errorf("at least one auth provider is required when auth is enabled")
	}

	defaultProvider := normalizeProviderName(cfg.DefaultProvider)
	if defaultProvider == "" {
		for name := range providerConfigs {
			defaultProvider = name
			break
		}
	}
	if _, ok := providerConfigs[defaultProvider]; !ok {
		return nil, "", fmt.Errorf("auth.default_provider %q is not configured", cfg.DefaultProvider)
	}

	providers := make(map[string]*oidcProvider, len(providerConfigs))
	for name, providerCfg := range providerConfigs {
		providerType := normalizeProviderName(providerCfg.Type)
		if providerType == "" {
			providerType = name
		}
		missingRequired := providerCfg.ClientID == "" || providerCfg.ClientSecret == "" || providerCfg.RedirectURL == "" || (providerType != "github" && providerCfg.IssuerURL == "")
		if missingRequired {
			if name == defaultProvider {
				return nil, "", fmt.Errorf("auth provider %q is incomplete", name)
			}
			continue
		}

		oauthConfig := &oauth2.Config{
			ClientID:     providerCfg.ClientID,
			ClientSecret: providerCfg.ClientSecret,
			RedirectURL:  providerCfg.RedirectURL,
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
		}
		var verifier *oidc.IDTokenVerifier
		issuerURL := providerCfg.IssuerURL
		if providerType == "github" {
			oauthConfig.Endpoint = github.Endpoint
			oauthConfig.Scopes = []string{"read:user", "user:email"}
			if issuerURL == "" {
				issuerURL = "https://github.com"
			}
		} else {
			provider, err := oidc.NewProvider(ctx, providerCfg.IssuerURL)
			if err != nil {
				return nil, "", fmt.Errorf("failed to create oidc provider %q: %w", name, err)
			}
			oauthConfig.Endpoint = provider.Endpoint()
			verifier = provider.Verifier(&oidc.Config{
				ClientID: providerCfg.ClientID,
			})
		}
		providers[name] = &oidcProvider{
			Name:        displayProviderName(name, providerCfg),
			Type:        providerType,
			IssuerURL:   issuerURL,
			oauthConfig: oauthConfig,
			verifier:    verifier,
		}
	}
	if len(providers) == 0 {
		return nil, "", fmt.Errorf("no complete auth providers are configured")
	}
	if _, ok := providers[defaultProvider]; !ok {
		return nil, "", fmt.Errorf("auth.default_provider %q is not complete", defaultProvider)
	}

	return providers, defaultProvider, nil
}

func normalizedProviderConfigs(cfg Config) (map[string]OIDCProviderConfig, error) {
	configs := make(map[string]OIDCProviderConfig)
	for name, providerCfg := range cfg.Providers {
		normalized := normalizeProviderName(name)
		if normalized == "" {
			normalized = normalizeProviderName(providerCfg.Name)
		}
		if normalized == "" {
			return nil, fmt.Errorf("auth provider name is required")
		}
		configs[normalized] = providerCfg
	}

	if raw := strings.TrimSpace(cfg.ProvidersJSON); raw != "" {
		parsed := map[string]OIDCProviderConfig{}
		if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
			return nil, fmt.Errorf("invalid auth.providers_json: %w", err)
		}
		for name, providerCfg := range parsed {
			normalized := normalizeProviderName(name)
			if normalized == "" {
				normalized = normalizeProviderName(providerCfg.Name)
			}
			if normalized == "" {
				return nil, fmt.Errorf("auth provider name is required")
			}
			configs[normalized] = providerCfg
		}
	}

	if len(configs) == 0 && strings.TrimSpace(cfg.IssuerURL) != "" {
		name := normalizeProviderName(cfg.DefaultProvider)
		if name == "" {
			name = "google"
		}
		configs[name] = OIDCProviderConfig{
			Name:         displayProviderName(name, OIDCProviderConfig{}),
			IssuerURL:    cfg.IssuerURL,
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			RedirectURL:  cfg.RedirectURL,
		}
	}

	// Override per-provider credentials from env vars injected via secretKeyRef.
	// Pattern: GATEWAY_AUTH_PROVIDER_<UPPERCASED_NAME>_CLIENT_ID / _CLIENT_SECRET
	// This allows provider client_id and client_secret to be sourced from
	// Kubernetes Secrets without embedding them in the ProvidersJSON blob.
	for name, providerCfg := range configs {
		upper := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		envPrefix := "GATEWAY_AUTH_PROVIDER_" + upper
		if id := strings.TrimSpace(os.Getenv(envPrefix + "_CLIENT_ID")); id != "" {
			providerCfg.ClientID = id
		}
		if secret := strings.TrimSpace(os.Getenv(envPrefix + "_CLIENT_SECRET")); secret != "" {
			providerCfg.ClientSecret = secret
		}
		configs[name] = providerCfg
	}

	return configs, nil
}

func buildProviderCatalog(cfg Config, active map[string]*oidcProvider, defaultProvider string) (map[string]authProviderResponse, error) {
	configs, err := normalizedProviderConfigs(cfg)
	if err != nil {
		return nil, err
	}
	catalog := make(map[string]authProviderResponse, len(configs))
	for name, providerCfg := range configs {
		activeProvider, enabled := active[name]
		displayName := displayProviderName(name, providerCfg)
		if enabled && activeProvider.Name != "" {
			displayName = activeProvider.Name
		}
		catalog[name] = authProviderResponse{
			Name:        name,
			DisplayName: displayName,
			Default:     name == defaultProvider,
			Enabled:     enabled,
		}
	}
	return catalog, nil
}

func normalizeProviderName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func displayProviderName(name string, cfg OIDCProviderConfig) string {
	if strings.TrimSpace(cfg.Name) != "" {
		return strings.TrimSpace(cfg.Name)
	}
	switch name {
	case "google":
		return "Google"
	case "github":
		return "GitHub"
	case "gitlab":
		return "GitLab"
	default:
		if name == "" {
			return "OIDC"
		}
		return strings.ToUpper(name[:1]) + name[1:]
	}
}

func (p *oidcProvider) identityClaims(ctx context.Context, token *oauth2.Token) (identityClaims, error) {
	if p.Type == "github" {
		return p.githubIdentityClaims(ctx, token)
	}
	if p.verifier == nil {
		return identityClaims{}, fmt.Errorf("oidc verifier is not configured")
	}
	rawIDToken, ok := token.Extra("id_token").(string)
	if !ok || rawIDToken == "" {
		return identityClaims{}, fmt.Errorf("id token is missing in token response")
	}
	idToken, err := p.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return identityClaims{}, fmt.Errorf("id token verification failed: %w", err)
	}
	var claims struct {
		Email         string   `json:"email"`
		EmailVerified bool     `json:"email_verified"`
		Name          string   `json:"name"`
		Picture       string   `json:"picture"`
		Groups        []string `json:"groups"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return identityClaims{}, err
	}
	return identityClaims{
		Email:         claims.Email,
		EmailVerified: claims.EmailVerified,
		Name:          claims.Name,
		Picture:       claims.Picture,
		Groups:        claims.Groups,
	}, nil
}

func (p *oidcProvider) githubIdentityClaims(ctx context.Context, token *oauth2.Token) (identityClaims, error) {
	client := p.oauthConfig.Client(ctx, token)
	userReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
	if err != nil {
		return identityClaims{}, err
	}
	userResp, err := client.Do(userReq)
	if err != nil {
		return identityClaims{}, err
	}
	defer userResp.Body.Close()
	if userResp.StatusCode < 200 || userResp.StatusCode >= 300 {
		return identityClaims{}, fmt.Errorf("github user endpoint returned %d", userResp.StatusCode)
	}
	var user struct {
		Name      string `json:"name"`
		Login     string `json:"login"`
		AvatarURL string `json:"avatar_url"`
		Email     string `json:"email"`
	}
	if err := json.NewDecoder(userResp.Body).Decode(&user); err != nil {
		return identityClaims{}, err
	}

	emailsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user/emails", nil)
	if err != nil {
		return identityClaims{}, err
	}
	emailsResp, err := client.Do(emailsReq)
	if err != nil {
		return identityClaims{}, err
	}
	defer emailsResp.Body.Close()
	if emailsResp.StatusCode < 200 || emailsResp.StatusCode >= 300 {
		return identityClaims{}, fmt.Errorf("github emails endpoint returned %d", emailsResp.StatusCode)
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.NewDecoder(emailsResp.Body).Decode(&emails); err != nil {
		return identityClaims{}, err
	}
	email := ""
	verified := false
	for _, candidate := range emails {
		if candidate.Primary && candidate.Verified {
			email = candidate.Email
			verified = true
			break
		}
	}
	if email == "" && user.Email != "" {
		email = user.Email
		verified = true
	}
	name := user.Name
	if name == "" {
		name = user.Login
	}
	return identityClaims{
		Email:         email,
		EmailVerified: verified,
		Name:          name,
		Picture:       user.AvatarURL,
	}, nil
}

func (m *Manager) LoginHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		logger := logging.FromRequest(r, m.logger).Named("auth")
		metrics.RecordAuth("login", "requested")
		m.auditAuth(r, "", "", audit.OutcomeSuccess, "login_requested")
		providerName := normalizeProviderName(r.URL.Query().Get("provider"))
		if providerName == "" {
			providerName = m.defaultProvider
		}
		provider, ok := m.providers[providerName]
		if !ok {
			logger.Warn("unknown auth provider requested", zap.String("provider", providerName))
			metrics.RecordAuth("login", "failed")
			http.Error(w, `{"error":"unknown auth provider"}`, http.StatusBadRequest)
			return
		}
		session := SessionFromContext(r.Context())
		if session == nil {
			logger.Warn("auth session missing in context")
			metrics.RecordAuth("login", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "login_session_missing")
			http.Error(w, `{"error":"authentication session unavailable"}`, http.StatusUnauthorized)
			return
		}

		state, err := randomState()
		if err != nil {
			logger.Warn("failed to generate oauth state", zap.Error(err))
			metrics.RecordAuth("login", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_state_generation_failed")
			http.Error(w, `{"error":"failed to generate state"}`, http.StatusInternalServerError)
			return
		}

		session.Values[sessionStateKey] = state
		session.Values[sessionProviderKey] = providerName
		session.Options = m.baseSessionOptions()

		if err := session.Save(r, w); err != nil {
			logger.Warn("failed to persist auth state", zap.Error(err))
			metrics.RecordAuth("login", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_state_persist_failed")
			http.Error(w, `{"error":"failed to start login"}`, http.StatusInternalServerError)
			return
		}
		metrics.RecordAuth("login", "success")

		http.Redirect(w, r, provider.oauthConfig.AuthCodeURL(state), http.StatusFound)
	}
}

func (m *Manager) CallbackHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		metrics.RecordAuth("callback", "requested")
		logger := logging.FromRequest(r, m.logger).Named("auth")
		session := SessionFromContext(r.Context())
		if session == nil {
			logger.Warn("auth session missing in context")
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "callback_session_missing")
			m.redirectCallbackError(w, r, "session_missing", "authentication session unavailable")
			return
		}

		if errParam := r.URL.Query().Get("error"); errParam != "" {
			logger.Warn("oauth callback returned error", zap.String("error", errParam))
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_callback_error")
			m.redirectCallbackError(w, r, "authorization_failed", errParam)
			return
		}

		state := r.URL.Query().Get("state")
		sessionState, ok := session.Values[sessionStateKey]
		if !ok {
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_state_missing")
			m.redirectCallbackError(w, r, "missing_oauth_state", "missing oauth state")
			return
		}
		sessionStateString, ok := sessionState.(string)
		if !ok || subtle.ConstantTimeCompare([]byte(state), []byte(sessionStateString)) != 1 {
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_state_invalid")
			m.redirectCallbackError(w, r, "invalid_oauth_state", "invalid oauth state")
			return
		}

		providerName, _ := toString(session.Values[sessionProviderKey])
		providerName = normalizeProviderName(providerName)
		if providerName == "" {
			providerName = m.defaultProvider
		}
		provider, ok := m.providers[providerName]
		if !ok {
			logger.Warn("auth callback referenced unknown provider", zap.String("provider", providerName))
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_provider_invalid")
			m.redirectCallbackError(w, r, "invalid_oauth_provider", "invalid oauth provider")
			return
		}

		code := r.URL.Query().Get("code")
		if code == "" {
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_code_missing")
			m.redirectCallbackError(w, r, "missing_authorization_code", "missing authorization code")
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()

		token, err := provider.oauthConfig.Exchange(ctx, code)
		if err != nil {
			logger.Warn("oauth code exchange failed", zap.Error(err))
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "oauth_code_exchange_failed")
			m.redirectCallbackError(w, r, "code_exchange_failed", "failed to exchange authorization code")
			return
		}

		claims, err := provider.identityClaims(ctx, token)
		if err != nil {
			logger.Warn("failed to resolve identity claims", zap.Error(err), zap.String("provider", providerName))
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "claims_decode_failed")
			m.redirectCallbackError(w, r, "claims_decode_failed", "failed to decode identity token")
			return
		}

		if claims.Email == "" || !claims.EmailVerified {
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, claims.Email, "", audit.OutcomeDenied, "email_unverified")
			m.redirectCallbackError(w, r, "email_unverified", "unverified email address")
			return
		}
		if _, err := mail.ParseAddress(claims.Email); err != nil {
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, claims.Email, "", audit.OutcomeFailure, "email_invalid")
			m.redirectCallbackError(w, r, "email_invalid", "invalid email in identity token")
			return
		}
		if !m.isAllowedDomain(claims.Email) {
			logger.Warn("authentication denied by email domain policy", zap.String("email", claims.Email))
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, claims.Email, "", audit.OutcomeDenied, "email_domain_denied")
			m.redirectCallbackError(w, r, "email_domain_denied", "access denied")
			return
		}

		effectiveRole, roles, teams, tools, canViewAll := m.resolveIdentity(claims.Email, map[string]any{
			"groups": claims.Groups,
		})
		if effectiveRole == "" {
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, claims.Email, "", audit.OutcomeDenied, "rbac_user_not_authorized")
			m.redirectCallbackError(w, r, "user_not_authorized", "user not authorized")
			return
		}

		session.Values[sessionStateKey] = nil
		session.Values[sessionProviderKey] = providerName
		session.Values[sessionEmailKey] = claims.Email
		session.Values[sessionNameKey] = claims.Name
		session.Values[sessionAvatarKey] = claims.Picture
		session.Values[sessionRoleKey] = effectiveRole
		session.Values[sessionRolesKey] = roles
		session.Values[sessionTeamKey] = teams
		session.Values[sessionGroupsKey] = claims.Groups
		session.Values[sessionToolsKey] = tools
		session.Values[sessionViewAllKey] = canViewAll
		session.Values[sessionAllowedKey] = true
		session.Values[sessionExpiresKey] = time.Now().Add(m.sessionTTL).Unix()
		session.Options = m.baseSessionOptions()

		if err := session.Save(r, w); err != nil {
			logger.Warn("failed to persist auth session", zap.Error(err))
			metrics.RecordAuth("callback", "failed")
			m.auditAuth(r, claims.Email, effectiveRole, audit.OutcomeFailure, "auth_session_save_failed")
			m.redirectCallbackError(w, r, "session_save_failed", "failed to save session")
			return
		}
		metrics.RecordAuth("callback", "success")
		m.auditAuth(r, claims.Email, effectiveRole, audit.OutcomeSuccess, "login_success")

		logger.Info("authentication succeeded",
			zap.String("email", claims.Email),
			zap.String("name", claims.Name),
			zap.String("role", effectiveRole),
		)

		redirect := m.cfg.SuccessRedirect
		if redirect == "" {
			redirect = "/"
		}
		http.Redirect(w, r, redirect, http.StatusFound)
	}
}

func (m *Manager) redirectCallbackError(w http.ResponseWriter, r *http.Request, code, reason string) {
	target := url.URL{Path: "/auth/callback"}
	query := target.Query()
	query.Set("error", code)
	if reason != "" {
		query.Set("reason", reason)
	}
	target.RawQuery = query.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (m *Manager) ProvidersHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		keys := make([]string, 0, len(m.providerCatalog))
		for key := range m.providerCatalog {
			keys = append(keys, key)
		}
		sort.Strings(keys)

		providers := make([]authProviderResponse, 0, len(keys))
		for _, key := range keys {
			providers = append(providers, m.providerCatalog[key])
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"defaultProvider": m.defaultProvider,
			"providers":       providers,
		})
	}
}

func (m *Manager) DefaultProvider() string {
	if m == nil {
		return ""
	}
	return m.defaultProvider
}

func (m *Manager) LogoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		metrics.RecordAuth("logout", "requested")
		logger := logging.FromRequest(r, m.logger).Named("auth")
		session := SessionFromContext(r.Context())
		if session == nil {
			logger.Warn("auth session missing in context")
			metrics.RecordAuth("logout", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "logout_session_missing")
			http.Error(w, `{"error":"authentication session unavailable"}`, http.StatusUnauthorized)
			return
		}

		for key := range session.Values {
			delete(session.Values, key)
		}
		session.Options = m.baseSessionOptions()
		session.Options.MaxAge = -1
		if err := session.Save(r, w); err != nil {
			logger.Warn("failed to remove auth session", zap.Error(err))
			metrics.RecordAuth("logout", "failed")
			m.auditAuth(r, "", "", audit.OutcomeFailure, "logout_session_clear_failed")
			http.Error(w, `{"error":"failed to logout"}`, http.StatusInternalServerError)
			return
		}

		logger.Info("user logged out")
		m.auditAuth(r, "", "", audit.OutcomeSuccess, "logout_success")

		redirect := m.cfg.LogoutRedirect
		if redirect == "" {
			redirect = m.cfg.SuccessRedirect
		}
		if redirect == "" {
			redirect = "/"
		}

		http.Redirect(w, r, redirect, http.StatusFound)
	}
}

func (m *Manager) MeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		metrics.RecordAuth("me", "requested")
		logger := logging.FromRequest(r, m.logger).Named("auth")
		user, ok := m.currentUser(r)
		if !ok {
			logger.Warn("unauthorized access to /api/auth/me")
			metrics.RecordAuth("me", "failed")
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		metrics.RecordAuth("me", "success")
		logger.Info("auth session validated", zap.String("email", user.Email))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(user)
	}
}

func (m *Manager) PermissionsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		metrics.RecordAuth("permissions", "requested")
		logger := logging.FromRequest(r, m.logger).Named("auth")
		user, ok := m.currentUserWithRole(r)
		if !ok {
			logger.Warn("unauthorized access to /api/auth/permissions")
			metrics.RecordAuth("permissions", "failed")
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		logger.Info("auth permissions requested", zap.String("email", user.Email), zap.String("role", user.Role))
		metrics.RecordAuth("permissions", "success")

		permissions := Permission{
			Email:                  user.Email,
			Role:                   user.Role,
			Roles:                  user.Roles,
			Teams:                  user.Teams,
			OwnershipLabelKey:      m.ownershipKey,
			CanViewAllEnvironments: user.ViewAll,
			Permissions:            m.permissionsForUser(user),
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(permissions)
	}
}

func (m *Manager) RBACMeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		metrics.RecordAuth("rbac_me", "requested")
		logger := logging.FromRequest(r, m.logger).Named("auth")
		user, ok := m.currentUserWithRole(r)
		if !ok {
			logger.Warn("unauthorized access to /api/rbac/me")
			metrics.RecordAuth("rbac_me", "failed")
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}

		response := RBACSelfDiagnostics{
			Email:             user.Email,
			Teams:             user.Teams,
			Roles:             user.Roles,
			OwnershipLabelKey: m.ownershipKey,
		}

		metrics.RecordAuth("rbac_me", "success")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	}
}

func (m *Manager) CSRFTokenHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		metrics.RecordAuth("csrf", "requested")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"token": csrf.Token(r),
		})
	}
}

func (m *Manager) AuthRequired(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger := logging.FromRequest(r, m.logger).Named("auth")
		if _, ok := m.currentUser(r); !ok {
			logger.Warn("auth required for protected endpoint")
			metrics.RecordAuth("required", "failed")
			m.auditAuth(r, "", "", audit.OutcomeDenied, "auth_required")
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		metrics.RecordAuth("required", "success")
		logger.Debug("auth required check passed")
		next.ServeHTTP(w, r)
	})
}

func (m *Manager) auditAuth(r *http.Request, email, role string, outcome audit.Outcome, reason string) {
	if m == nil || m.audit == nil {
		return
	}
	m.audit.Emit(r.Context(), audit.FromRequest(r, audit.Event{
		Type:      audit.EventAuthentication,
		Outcome:   outcome,
		UserEmail: email,
		UserRole:  role,
		Action:    reason,
		Reason:    reason,
	}))
}

func (m *Manager) CSRFMiddleware() func(http.Handler) http.Handler {
	return m.csrfProtecter
}

func (m *Manager) currentUser(r *http.Request) (*User, bool) {
	session := SessionFromContext(r.Context())
	if session == nil {
		var ok bool
		session, ok = m.sessionFromRequest(r)
		if !ok {
			return nil, false
		}
	}
	return m.userFromSession(session)
}

func (m *Manager) userFromSession(session *sessions.Session) (*User, bool) {
	if session == nil {
		return nil, false
	}

	expiresAt, hasExpiry := toInt64(session.Values[sessionExpiresKey])
	if !hasExpiry || time.Unix(expiresAt, 0).Before(time.Now().UTC()) {
		return nil, false
	}

	email, ok := toString(session.Values[sessionEmailKey])
	if !ok || email == "" {
		return nil, false
	}
	name, _ := toString(session.Values[sessionNameKey])
	avatar, _ := toString(session.Values[sessionAvatarKey])
	allowed, _ := toBool(session.Values[sessionAllowedKey])
	if !allowed {
		return nil, false
	}
	providerName, _ := toString(session.Values[sessionProviderKey])

	return &User{
		Email:    email,
		Name:     name,
		Avatar:   avatar,
		Provider: DetectProvider(providerName),
	}, true
}

func (m *Manager) currentUserWithRole(r *http.Request) (*User, bool) {
	session := SessionFromContext(r.Context())
	if session == nil {
		var ok bool
		session, ok = m.sessionFromRequest(r)
		if !ok {
			return nil, false
		}
	}

	user, ok := m.userFromSession(session)
	if !ok {
		return nil, false
	}

	user.Role = roleReadOnly
	if role, ok := toString(session.Values[sessionRoleKey]); ok {
		user.Role = role
	}
	if user.Role == "" {
		user.Role = roleReadOnly
	}

	user.Teams = toStringSlice(session.Values[sessionTeamKey])
	if user.Teams == nil {
		user.Teams = []string{}
	}
	user.Roles = toStringSlice(session.Values[sessionRolesKey])
	if len(user.Roles) == 0 && user.Role != "" {
		user.Roles = []string{user.Role}
	}
	user.Tools = toStringSlice(session.Values[sessionToolsKey])
	user.ViewAll, _ = toBool(session.Values[sessionViewAllKey])

	if m.rbacFile != nil {
		groups := toStringSlice(session.Values[sessionGroupsKey])
		role, roles, teams, tools, canViewAll := m.resolveIdentity(user.Email, map[string]any{
			"groups": groups,
		})
		if role == "" {
			return nil, false
		}
		user.Role = role
		user.Roles = roles
		user.Teams = teams
		user.Tools = tools
		user.ViewAll = canViewAll
	}

	if m.rbacEnabled && len(user.Teams) == 0 {
		return nil, false
	}

	return user, true
}

func (m *Manager) sessionFromRequest(r *http.Request) (*sessions.Session, bool) {
	if m == nil || m.store == nil || r == nil {
		return nil, false
	}
	session, err := m.store.Get(r, SessionCookieName)
	if err != nil {
		return nil, false
	}
	return session, true
}

// CurrentUser returns authenticated user context with RBAC role and teams when available.
// It is intended for API authorization checks outside the auth package.
func (m *Manager) CurrentUser(r *http.Request) (*User, bool) {
	return m.currentUserWithRole(r)
}

// SessionStore exposes the underlying gorilla session store used by auth handlers.
func (m *Manager) SessionStore() sessions.Store {
	if m == nil {
		return nil
	}
	return m.store
}

func (m *Manager) CanReadEnvironment(user *User, envLabels map[string]string) bool {
	if user == nil {
		return false
	}
	if user.ViewAll || user.Role == roleAdmin {
		return true
	}

	team := m.teamFromLabels(envLabels)
	if team == "" {
		return false
	}

	for _, memberTeam := range user.Teams {
		if memberTeam == "*" || strings.EqualFold(memberTeam, team) {
			return true
		}
	}

	return false
}

func (m *Manager) CanAccessTool(user *User, action string, tools ...string) bool {
	if user == nil {
		return false
	}
	if m.rbacFile != nil || len(user.Tools) > 0 {
		if len(tools) == 0 {
			return action == actionRead
		}
		if !intersects(user.Tools, tools) {
			return false
		}
		return true
	}
	if m.isPrivileged(user.Role) {
		return true
	}
	if user.Role == roleAdmin {
		return true
	}
	if action == actionLaunch {
		return false
	}
	return user.Role == roleReadOnly
}

func (m *Manager) CanLaunchProxy(user *User, envLabels map[string]string, tool string) AccessDecision {
	if user == nil {
		return AccessDecision{Allowed: false, Reason: "authentication required"}
	}

	requiredTeam := m.teamFromLabels(envLabels)
	userTeams := append([]string(nil), user.Teams...)
	userRole := user.Role
	if !m.CanReadEnvironment(user, envLabels) {
		reason := "user is not a member of the environment owner team"
		if requiredTeam != "" {
			key := strings.TrimSpace(m.ownershipKey)
			if key == "" {
				key = environment.EnvironmentTeamLabel
			}
			reason = fmt.Sprintf("%s role requires team membership in %s=%s", user.Role, key, requiredTeam)
		}
		return AccessDecision{
			Allowed:      false,
			Reason:       reason,
			RequiredTeam: requiredTeam,
			UserTeams:    userTeams,
			UserRole:     userRole,
		}
	}

	if !m.CanAccessTool(user, actionLaunch, tool) && !m.canLaunchByRole(user) {
		return AccessDecision{
			Allowed:      false,
			Reason:       fmt.Sprintf("role %s is not allowed to launch %s", user.Role, tool),
			RequiredTeam: requiredTeam,
			UserTeams:    userTeams,
			UserRole:     userRole,
		}
	}

	return AccessDecision{
		Allowed:      true,
		RequiredTeam: requiredTeam,
		UserTeams:    userTeams,
		UserRole:     userRole,
	}
}

func (m *Manager) CanAccessLogs(user *User, envLabels map[string]string) AccessDecision {
	if user == nil {
		return AccessDecision{Allowed: false, Reason: "authentication required"}
	}

	requiredTeam := m.teamFromLabels(envLabels)
	userTeams := append([]string(nil), user.Teams...)
	if user.ViewAll || user.Role == roleAdmin {
		return AccessDecision{
			Allowed:      true,
			RequiredTeam: requiredTeam,
			UserTeams:    userTeams,
		}
	}

	if requiredTeam == "" {
		key := strings.TrimSpace(m.ownershipKey)
		if key == "" {
			key = environment.EnvironmentTeamLabel
		}
		return AccessDecision{
			Allowed:      false,
			Reason:       fmt.Sprintf("pod logs require environment ownership label %s", key),
			RequiredTeam: requiredTeam,
			UserTeams:    userTeams,
		}
	}

	if !userHasRole(user, roleDeveloper) {
		return AccessDecision{
			Allowed:      false,
			Reason:       fmt.Sprintf("pod logs require developer role and team membership in %s=%s", m.ownershipLabelForReason(), requiredTeam),
			RequiredTeam: requiredTeam,
			UserTeams:    userTeams,
		}
	}

	if !m.CanReadEnvironment(user, envLabels) {
		return AccessDecision{
			Allowed:      false,
			Reason:       fmt.Sprintf("developer role requires team membership in %s=%s to read pod logs", m.ownershipLabelForReason(), requiredTeam),
			RequiredTeam: requiredTeam,
			UserTeams:    userTeams,
		}
	}

	return AccessDecision{
		Allowed:      true,
		RequiredTeam: requiredTeam,
		UserTeams:    userTeams,
	}
}

func (m *Manager) canLaunchByRole(user *User) bool {
	if user == nil || m.rbacFile != nil || len(user.Tools) > 0 {
		return false
	}
	return user.Role == roleAdmin || user.Role == roleDeveloper || m.isPrivileged(user.Role)
}

func (m *Manager) ownershipLabelForReason() string {
	key := strings.TrimSpace(m.ownershipKey)
	if key == "" {
		key = environment.EnvironmentTeamLabel
	}
	return key
}

func (m *Manager) teamFromLabels(labels map[string]string) string {
	if labels == nil {
		return ""
	}
	key := strings.TrimSpace(m.ownershipKey)
	if key == "" {
		key = environment.EnvironmentTeamLabel
	}
	return strings.TrimSpace(labels[key])
}

func (m *Manager) permissionsForUser(user *User) map[string]AccessLevel {
	permissions := map[string]AccessLevel{
		"mysql":    {Read: true, Launch: false},
		"mongodb":  {Read: true, Launch: false},
		"rabbitmq": {Read: true, Launch: false},
		"admin-ui": {Read: true, Launch: false},
		"logs":     {Read: true, Launch: false},
	}

	if m.rbacFile != nil || len(user.Tools) > 0 {
		// Reset all legacy defaults to denied so tools not in user.Tools are hidden.
		for tool := range permissions {
			permissions[tool] = AccessLevel{Read: false, Launch: false}
		}
		// Build permissions from user.Tools — handles any tool, including new ones
		// (redis, postgresql, etc.) that are not in the legacy hardcoded set above.
		for _, tool := range user.Tools {
			if tool == "logs" {
				permissions[tool] = AccessLevel{Read: true, Launch: false}
			} else {
				permissions[tool] = AccessLevel{Read: true, Launch: true}
			}
		}
		if user.ViewAll || userHasRole(user, roleAdmin) || userHasRole(user, roleDeveloper) {
			permissions["logs"] = AccessLevel{Read: true, Launch: false}
		}
		return permissions
	}

	if user.Role == roleAdmin || user.Role == roleDeveloper {
		for tool, permission := range permissions {
			if tool != "logs" {
				permission.Launch = true
				permissions[tool] = permission
			}
		}
	}

	return permissions
}

func (m *Manager) resolveIdentity(email string, claims map[string]any) (string, []string, []string, []string, bool) {
	if m.rbacFile != nil {
		resolved := m.rbacFile.ResolveIdentity(rbacconfig.Identity{Email: email, Claims: claims})
		if len(resolved.Roles) == 0 {
			return "", nil, nil, nil, false
		}
		return primaryRole(resolved.Roles), resolved.Roles, resolved.Teams, resolved.AllowedTools, resolved.CanViewAllEnvironments
	}

	if !m.rbacEnabled {
		return roleAdmin, []string{roleAdmin}, []string{"*"}, nil, true
	}

	if user, ok := m.rbacUsers[strings.ToLower(strings.TrimSpace(email))]; ok {
		role := user.role
		return role, []string{role}, toSlice(user.teams), nil, role == roleAdmin
	}

	if m.defaultRole == roleAdmin || m.defaultRole == roleDeveloper || m.defaultRole == roleReadOnly {
		return m.defaultRole, []string{m.defaultRole}, []string{"*"}, nil, m.defaultRole == roleAdmin
	}

	return "", nil, nil, nil, false
}

func parseRBACUsers(cfg RBACConfig) (map[string]rbacUser, error) {
	if !cfg.Enabled {
		return nil, nil
	}

	users := make(map[string]rbacUser, len(cfg.Users))
	for _, rawUser := range cfg.Users {
		email := strings.ToLower(strings.TrimSpace(rawUser.Email))
		if email == "" {
			return nil, fmt.Errorf("rbac.users entry requires email")
		}
		role := normalizeRole(rawUser.Role)
		if role == "" {
			return nil, fmt.Errorf("rbac.users[%s]: invalid or missing role", email)
		}

		teams := make(map[string]struct{}, len(rawUser.Teams))
		for _, team := range rawUser.Teams {
			team = strings.ToLower(strings.TrimSpace(team))
			if team == "" {
				continue
			}
			teams[team] = struct{}{}
		}
		if len(teams) == 0 && role != roleAdmin {
			teams["*"] = struct{}{}
		}

		users[email] = rbacUser{
			role:  role,
			teams: teams,
		}
	}

	return users, nil
}

func normalizeRole(role string) string {
	switch normalized := strings.ToLower(strings.TrimSpace(role)); normalized {
	case roleAdmin, roleDeveloper, roleReadOnly:
		return normalized
	default:
		return ""
	}
}

func primaryRole(roles []string) string {
	for _, preferred := range []string{roleAdmin, roleDeveloper, roleReadOnly} {
		if contains(roles, preferred) {
			return preferred
		}
	}
	if len(roles) == 0 {
		return ""
	}
	return roles[0]
}

func contains(values []string, target string) bool {
	target = strings.ToLower(strings.TrimSpace(target))
	for _, value := range values {
		if strings.ToLower(strings.TrimSpace(value)) == target {
			return true
		}
	}
	return false
}

func intersects(left, right []string) bool {
	for _, value := range right {
		if contains(left, value) {
			return true
		}
	}
	return false
}

func userHasRole(user *User, role string) bool {
	if user == nil {
		return false
	}
	if user.Role == role {
		return true
	}
	return contains(user.Roles, role)
}

func (m *Manager) isPrivileged(role string) bool {
	return role == roleAdmin || role == roleDeveloper
}

func (m *Manager) isAllowedDomain(email string) bool {
	if len(m.cfg.AllowedDomains) == 0 {
		return false
	}
	_, domain, ok := strings.Cut(email, "@")
	if !ok {
		return false
	}
	domain = strings.ToLower(domain)
	for _, allowed := range m.cfg.AllowedDomains {
		if domain == strings.ToLower(strings.TrimSpace(allowed)) {
			return true
		}
	}
	return false
}

func (m *Manager) baseSessionOptions() *sessions.Options {
	return &sessions.Options{
		Path:     "/",
		MaxAge:   int(m.sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.cfg.CookieSecure,
		// OAuth callbacks are top-level cross-site redirects from the identity
		// provider, so Strict cookies drop the stored state before validation.
		SameSite: http.SameSiteLaxMode,
	}
}

func randomState() (string, error) {
	const bytesLen = 32
	buffer := make([]byte, bytesLen)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func toString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func toInt64(v any) (int64, bool) {
	switch value := v.(type) {
	case int64:
		return value, true
	case int:
		return int64(value), true
	case int32:
		return int64(value), true
	case float64:
		return int64(value), true
	default:
		return 0, false
	}
}

func toBool(v any) (bool, bool) {
	switch value := v.(type) {
	case bool:
		return value, true
	case string:
		return value == "true", true
	default:
		return false, false
	}
}

func toStringSlice(v any) []string {
	switch value := v.(type) {
	case []string:
		result := make([]string, 0, len(value))
		for _, team := range value {
			team = strings.ToLower(strings.TrimSpace(team))
			if team == "" {
				continue
			}
			result = append(result, team)
		}
		return result
	case []interface{}:
		result := make([]string, 0, len(value))
		for _, team := range value {
			parsed, ok := team.(string)
			if !ok {
				continue
			}
			parsed = strings.ToLower(strings.TrimSpace(parsed))
			if parsed == "" {
				continue
			}
			result = append(result, parsed)
		}
		return result
	default:
		return nil
	}
}

func toSlice(values map[string]struct{}) []string {
	result := make([]string, 0, len(values))
	for value := range values {
		result = append(result, value)
	}
	return result
}
