package app

import (
    "context"
    "fmt"
    "os"
    "os/signal"
    "syscall"

    "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
    "go.uber.org/zap"
)

// App coordinates gateway runtime bootstrap and lifecycle.
type App struct {
    cfg    *config.Config
    logger *zap.Logger
}

// Bootstrap creates an app instance from prepared config.
func Bootstrap(cfg *config.Config, logger *zap.Logger) (*App, error) {
    if cfg == nil {
        return nil, fmt.Errorf("config is required")
    }

    if logger == nil {
        return nil, fmt.Errorf("logger is required")
    }

    return &App{cfg: cfg, logger: logger}, nil
}

// Run starts the application and waits for shutdown signal.
func (a *App) Run() error {
    ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
    defer stop()
    defer func() {
        if a.logger != nil {
            _ = a.logger.Sync()
        }
    }()

    if a.logger == nil {
        return fmt.Errorf("app logger is nil")
    }

    return Run(ctx, a.cfg, a.logger)
}
