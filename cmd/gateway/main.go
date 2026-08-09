package main

import (
	"os"

	gateway "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/app"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"go.uber.org/zap"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		panic(err)
	}

	app, err := gateway.Bootstrap(cfg, mustNewLogger())
	if err != nil {
		mustNewLogger().Fatal("bootstrap failed", zap.Error(err))
	}

	if err := app.Run(); err != nil {
		mustNewLogger().Fatal("run failed", zap.Error(err))
	}
}

func mustNewLogger() *zap.Logger {
	logger, err := zap.NewProduction()
	if err != nil {
		_, _ = os.Stderr.WriteString("failed to init logger: " + err.Error() + "\n")
		panic(err)
	}
	return logger
}
