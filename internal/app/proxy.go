package app

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"go.uber.org/zap"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/audit"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	proxypkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/proxy"
)

type ProxyService struct {
	Handler http.Handler
}

type proxyDependencies struct {
	listEnvironments func() []environment.Environment
	listAdminUI      func(string) []environment.AdminUI
	listAllAdminUI   func() []environment.AdminUI
	listServices     func(string) []environment.Service
	listAllServices  func() []environment.Service
}

// NewProxyService builds the proxy registry and handler.
func NewProxyService(cfg *config.Config, deps proxyDependencies, logger *zap.Logger, auditPipeline *audit.Pipeline) (*ProxyService, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is required")
	}
	if logger == nil {
		return nil, fmt.Errorf("logger is required")
	}

	requestTimeout, err := time.ParseDuration(cfg.Proxy.RequestTimeout)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy.request_timeout: %w", err)
	}
	dialTimeout, err := time.ParseDuration(cfg.Proxy.DialTimeout)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy.dial_timeout: %w", err)
	}
	responseHeaderTimeout, err := time.ParseDuration(cfg.Proxy.ResponseHeaderTimeout)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy.response_header_timeout: %w", err)
	}
	idleConnTimeout, err := time.ParseDuration(cfg.Proxy.IdleConnTimeout)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy.idle_conn_timeout: %w", err)
	}
	keepAlive, err := time.ParseDuration(cfg.Proxy.KeepAlive)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy.keep_alive: %w", err)
	}
	routeCacheTTL, err := time.ParseDuration(cfg.Proxy.RouteCacheTTL)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy.route_cache_ttl: %w", err)
	}

	proxyRegistry := proxypkg.NewDiscoveryRegistry(
		deps.listServices,
		proxypkg.UpstreamRegistryConfig{
			Scheme:           "http",
			ListEnvironments: deps.listEnvironments,
			ListAdminUI:      deps.listAdminUI,
			ListAllAdminUI:   deps.listAllAdminUI,
			ListAllServices:  deps.listAllServices,
			RefreshInterval:  routeCacheTTL,
			Logger:           logger,
		},
	)
	if err := proxyRegistry.Start(context.Background(), routeCacheTTL); err != nil {
		return nil, fmt.Errorf("proxy discovery registry startup failed: %w", err)
	}

	proxyEngine, err := proxypkg.NewHandler(proxypkg.EngineConfig{
		Enabled:                cfg.Proxy.Enabled,
		BasePath:               cfg.Proxy.BasePath,
		AdminRouteMode:         cfg.Proxy.AdminRouteMode,
		AdminRouteHost:         cfg.Proxy.AdminRouteHost,
		AdminToolsCookieDomain: cfg.Proxy.AdminToolsCookieDomain,
		RequestTimeout:         requestTimeout,
		DialTimeout:            dialTimeout,
		ResponseHeaderTimeout:  responseHeaderTimeout,
		IdleConnTimeout:        idleConnTimeout,
		KeepAlive:              keepAlive,
		MaxIdleConns:           cfg.Proxy.MaxIdleConns,
		MaxConnsPerHost:        cfg.Proxy.MaxConnsPerHost,
		Registry:               proxyRegistry,
		Logger:                 logger,
		Audit:                  auditPipeline,
	})
	if err != nil {
		return nil, fmt.Errorf("proxy initialization failed: %w", err)
	}

	return &ProxyService{Handler: proxyEngine}, nil
}
