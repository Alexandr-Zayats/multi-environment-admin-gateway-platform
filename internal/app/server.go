package app

import (
	"net/http"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
)

type HTTPServer struct {
	*http.Server
}

func NewHTTPServer(cfg *config.Config, handler http.Handler) *http.Server {
	if cfg == nil {
		return &http.Server{
			Addr:    ":8080",
			Handler: handler,
		}
	}

	return &http.Server{
		Addr:              cfg.Addr(),
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       time.Minute * 2,
	}
}
