package app

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/zap"

	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
)

// NewSessionStore initializes the configured session backend.
func NewSessionStore(ctx context.Context, cfg *config.Config, logger *zap.Logger) (sessionstore.Store, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	if logger == nil {
		return nil, fmt.Errorf("logger is required")
	}

	backend := strings.ToLower(strings.TrimSpace(cfg.Session.Backend))
	if backend == "" {
		backend = "memory"
	}

	switch backend {
	case "memory", "in-memory":
		logger.Info("using in-memory session store")
		return sessionstore.NewMemoryStore(), nil
	case "redis":
		store, err := sessionstore.NewRedisStore(ctx, sessionstore.RedisConfig{
			Address:   cfg.Session.Redis.Address,
			Username:  cfg.Session.Redis.Username,
			Password:  cfg.Session.Redis.Password,
			DB:        cfg.Session.Redis.DB,
			KeyPrefix: cfg.Session.KeyPrefix,
			TLS:       cfg.Session.Redis.TLS,
		})
		if err != nil {
			return nil, err
		}
		logger.Info("using redis session store", zap.String("address", cfg.Session.Redis.Address), zap.String("keyPrefix", cfg.Session.KeyPrefix))
		return store, nil
	default:
		return nil, fmt.Errorf("unsupported session backend %q", cfg.Session.Backend)
	}
}
