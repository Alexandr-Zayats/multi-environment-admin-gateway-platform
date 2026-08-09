package app

import (
	"context"
	"fmt"
	"os"
	"strings"

	"go.uber.org/zap"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/audit"
	authpkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/auth"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	rbacconfig "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/rbac"
)

type AuthService struct {
	Manager *authpkg.Manager
}

// NewAuthService builds auth manager from gateway config.
func NewAuthService(ctx context.Context, cfg *config.Config, logger *zap.Logger, emitter audit.Emitter) (*AuthService, error) {
	if logger == nil {
		return nil, fmt.Errorf("logger is required")
	}
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}

	authRBACConfig := authRBACConfigFromConfig(cfg.RBAC)
	if rbacPath := strings.TrimSpace(os.Getenv("RBAC_CONFIG_FILE")); rbacPath != "" {
		strict := envBoolDefault("RBAC_CONFIG_STRICT", true)
		loadedRBAC, err := rbacconfig.LoadFile(rbacPath, rbacconfig.LoadOptions{Strict: strict})
		if err != nil {
			return nil, fmt.Errorf("invalid RBAC config: %w", err)
		}
		authRBACConfig = authRBACConfigFromFile(*loadedRBAC)
		logger.Info("loaded RBAC config",
			zap.String("path", rbacPath),
			zap.Bool("strict", strict),
			zap.Int("roles", len(loadedRBAC.Roles)),
			zap.Int("teams", len(loadedRBAC.Teams)),
			zap.String("ownershipLabelKey", loadedRBAC.OwnershipLabelKey),
		)
	}

	manager, err := authpkg.New(ctx, logger, authpkg.Config{
		Enabled:         cfg.Auth.Enabled,
		DefaultProvider: cfg.Auth.DefaultProvider,
		IssuerURL:       cfg.Auth.IssuerURL,
		ClientID:        cfg.Auth.ClientID,
		ClientSecret:    cfg.Auth.ClientSecret,
		RedirectURL:     cfg.Auth.RedirectURL,
		Providers:       authProvidersFromConfig(cfg.Auth.Providers),
		ProvidersJSON:   cfg.Auth.ProvidersJSON,
		CookieSecret:    cfg.Auth.CookieSecret,
		CSRFSecret:      cfg.Auth.CSRFSecret,
		SessionTTL:      cfg.Auth.SessionTTL,
		AllowedDomains:  cfg.Auth.AllowedDomains,
		CookieSecure:    cfg.Auth.CookieSecure,
		SuccessRedirect: cfg.Auth.SuccessRedirect,
		LogoutRedirect:  cfg.Auth.LogoutRedirect,
		Audit:           emitter,
		RBAC:            authRBACConfig,
	})
	if err != nil {
		return nil, err
	}

	return &AuthService{Manager: manager}, nil
}

func authRBACConfigFromFile(cfg rbacconfig.Config) authpkg.RBACConfig {
	fileConfig := cfg
	return authpkg.RBACConfig{
		Enabled:           true,
		OwnershipLabelKey: cfg.OwnershipLabelKey,
		FileConfig:        &fileConfig,
	}
}

func authRBACConfigFromConfig(cfg config.RBACConfig) authpkg.RBACConfig {
	users := make([]authpkg.RBACUser, 0, len(cfg.Users))
	for _, user := range cfg.Users {
		users = append(users, authpkg.RBACUser{
			Email: user.Email,
			Role:  user.Role,
			Teams: append([]string{}, user.Teams...),
		})
	}
	return authpkg.RBACConfig{
		Enabled:     cfg.Enabled,
		DefaultRole: cfg.DefaultRole,
		Users:       users,
	}
}

func authProvidersFromConfig(providers map[string]config.OIDCProviderConfig) map[string]authpkg.OIDCProviderConfig {
	if len(providers) == 0 {
		return nil
	}
	result := make(map[string]authpkg.OIDCProviderConfig, len(providers))
	for name, provider := range providers {
		result[name] = authpkg.OIDCProviderConfig{
			Name:         provider.Name,
			Type:         provider.Type,
			IssuerURL:    provider.IssuerURL,
			ClientID:     provider.ClientID,
			ClientSecret: provider.ClientSecret,
			RedirectURL:  provider.RedirectURL,
		}
	}
	return result
}
