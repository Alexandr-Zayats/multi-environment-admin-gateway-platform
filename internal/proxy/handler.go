package proxy

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/audit"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"go.uber.org/zap"
)

type EngineConfig struct {
	Enabled                bool
	BasePath               string
	AdminRouteMode         string
	AdminRouteHost         string
	AdminToolsCookieDomain string
	RequestTimeout         time.Duration
	DialTimeout            time.Duration
	ResponseHeaderTimeout  time.Duration
	IdleConnTimeout        time.Duration
	KeepAlive              time.Duration
	MaxIdleConns           int
	MaxConnsPerHost        int
	Registry               Registry
	Logger                 *zap.Logger
	Audit                  audit.Emitter
}

type handler struct {
	enabled                bool
	basePath               string
	adminRouteMode         string
	adminRouteHost         string
	adminToolsCookieDomain string
	requestTimeout         time.Duration
	responseHeaderTimeout  time.Duration
	dialTimeout            time.Duration
	idleConnTimeout        time.Duration
	keepAlive              time.Duration
	maxIdleConns           int
	maxConnsPerHost        int
	registry               Registry
	logger                 *zap.Logger
	audit                  audit.Emitter
	bufferPool             *proxyBufferPool
}

type proxyResponseWriter struct {
	http.ResponseWriter
	status int
	size   int64
}

type proxyBufferPool struct {
	pool sync.Pool
}

func newProxyBufferPool() *proxyBufferPool {
	return &proxyBufferPool{
		pool: sync.Pool{
			// Store *[]byte to avoid an allocation when Put is called
			// (SA6002: sync.Pool.Put argument should be pointer-like).
			New: func() any {
				b := make([]byte, 32*1024)
				return &b
			},
		},
	}
}

type contextKey string

const (
	upstreamPathKey contextKey = "gateway-upstream-path"
	routePrefixKey  contextKey = "gateway-route-prefix"
)

var proxySegmentValidator = regexp.MustCompile(`(?i)^[a-z0-9][a-z0-9._-]{0,62}$`)
var (
	htmlAttributeURLRewriter = regexp.MustCompile(`(?i)(\b(?:href|src|action|poster|data-src)\s*=\s*)(["'])([^"'>\s]+)`)
	htmlAttributeURLUnquoted = regexp.MustCompile(`(?i)(\b(?:href|src|action|poster|data-src)\s*=\s*)([^\"'\s>]+)`)
	htmlSrcSetURLRewriter    = regexp.MustCompile(`(?i)(\bsrcset\s*=\s*)(["'])([^"']+)`)
	htmlSrcSetURLUnquoted    = regexp.MustCompile(`(?i)(\bsrcset\s*=\s*)([^\"'\s>]+)`)
	htmlCSSURLRewriter       = regexp.MustCompile(`(?i)url\(\s*(?:(\"[^\"]+\")|('[^']+')|([^)\s]+))\s*\)`)
	htmlHeadTagRe            = regexp.MustCompile(`(?i)<head\b[^>]*>`)
	htmlBaseHrefExistsRe     = regexp.MustCompile(`(?i)<base\b[^>]*\bhref\b`)
	pmaAbsURIAssignRe        = regexp.MustCompile(`(?i)((?:var\s+)?pma_absolute_uri\s*=\s*)(["'])(/[^"']*)`)
	pmaAbsURISetRe           = regexp.MustCompile(`(?i)(['"]pma_absolute_uri['"]\s*,\s*)(["'])(/[^"']*)`)
)

const maxHTMLRewriteBytes = 2 * 1024 * 1024
const (
	adminRouteModePathPrefix = "path-prefix"
	adminRouteModeSubdomain  = "subdomain"
)

type parsePathConfig struct {
	host           string
	adminRouteMode string
	adminRouteHost string
}

type parsePathOption func(*parsePathConfig)

func WithHost(host string) parsePathOption {
	return func(cfg *parsePathConfig) {
		cfg.host = strings.ToLower(strings.TrimSpace(host))
	}
}

func WithAdminRouteMode(mode string) parsePathOption {
	return func(cfg *parsePathConfig) {
		cfg.adminRouteMode = normalizeAdminRouteMode(mode)
	}
}

func WithAdminRouteHost(host string) parsePathOption {
	return func(cfg *parsePathConfig) {
		cfg.adminRouteHost = strings.TrimSpace(strings.ToLower(host))
	}
}

func normalizeAdminRouteMode(mode string) string {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized == "" || normalized == adminRouteModePathPrefix {
		return adminRouteModePathPrefix
	}
	if normalized == adminRouteModeSubdomain {
		return adminRouteModeSubdomain
	}
	return adminRouteModePathPrefix
}

func sanitizeProxyHost(raw string) string {
	host := strings.TrimSpace(raw)
	if host == "" {
		return ""
	}

	host = strings.TrimSpace(strings.TrimSuffix(host, "."))
	if strings.HasPrefix(host, "[") {
		if end := strings.Index(host, "]"); end > 0 {
			if portIdx := strings.Index(host[end+1:], ":"); portIdx >= 0 {
				return strings.ToLower(host[1:end])
			}
			return strings.ToLower(host[1:end])
		}
		return ""
	}

	normalized, _, err := net.SplitHostPort(host)
	if err == nil {
		return strings.ToLower(normalized)
	}
	return strings.ToLower(host)
}

func normalizeAdminRouteHost(raw string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(sanitizeProxyHost(raw), ".")), "."))
}

func parsePathInSubdomainMode(rawPath string, cfg parsePathConfig) (environmentName, target, rewrittenPath, routePrefix string, err error) {
	subdomainEnv := sanitizeProxyHost(cfg.host)
	if subdomainEnv == "" {
		return "", "", "", "", errors.New("host missing")
	}

	adminHost := normalizeAdminRouteHost(cfg.adminRouteHost)
	if adminHost == "" {
		return "", "", "", "", errors.New("admin host missing")
	}

	suffix := "." + adminHost
	if !strings.HasSuffix(subdomainEnv, suffix) {
		return "", "", "", "", errors.New("not an admin subdomain")
	}

	environmentName = strings.TrimSuffix(subdomainEnv, suffix)
	if environmentName == "" || strings.Contains(environmentName, ".") {
		return "", "", "", "", errors.New("invalid admin subdomain")
	}

	if err := validateProxySegment(environmentName); err != nil {
		return "", "", "", "", err
	}

	path := strings.TrimSuffix(strings.TrimSpace(rawPath), "/")
	if path == "" {
		path = "/"
	}
	path = strings.TrimPrefix(path, "/")
	if path == "" {
		rewrittenPath = "/"
	} else {
		rewrittenPath = "/" + path
	}

	if hasInvalidProxyPath(rewrittenPath) {
		return "", "", "", "", errors.New("path contains invalid characters")
	}

	return environmentName, "admin", rewrittenPath, "", nil
}

func NewHandler(cfg EngineConfig) (http.Handler, error) {
	if cfg.Logger == nil {
		return nil, errors.New("proxy logger is required")
	}
	if cfg.Registry == nil {
		return nil, errors.New("proxy registry is required")
	}
	return &handler{
		enabled:                cfg.Enabled,
		basePath:               normalizePath(cfg.BasePath),
		adminRouteMode:         normalizeAdminRouteMode(cfg.AdminRouteMode),
		adminRouteHost:         strings.TrimSpace(strings.ToLower(cfg.AdminRouteHost)),
		adminToolsCookieDomain: strings.TrimSpace(cfg.AdminToolsCookieDomain),
		requestTimeout:         cfg.RequestTimeout,
		dialTimeout:            cfg.DialTimeout,
		responseHeaderTimeout:  cfg.ResponseHeaderTimeout,
		idleConnTimeout:        cfg.IdleConnTimeout,
		keepAlive:              cfg.KeepAlive,
		maxIdleConns:           cfg.MaxIdleConns,
		maxConnsPerHost:        cfg.MaxConnsPerHost,
		registry:               cfg.Registry,
		logger:                 cfg.Logger,
		audit:                  cfg.Audit,
		bufferPool:             newProxyBufferPool(),
	}, nil
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.enabled {
		http.Error(w, `{"error":"proxy engine is disabled"}`, http.StatusNotFound)
		return
	}

	logger := logging.FromRequest(r, h.logger)

	environment, target, rewrittenPath, routePrefix, parseErr := ParsePath(
		r.URL.Path,
		h.basePath,
		WithHost(r.Host),
		WithAdminRouteMode(h.adminRouteMode),
		WithAdminRouteHost(h.adminRouteHost),
	)
	if parseErr != nil {
		metrics.RecordProxyError("unknown", "unknown", "parse_failed")
		logger.Warn(
			"proxy path parse failed",
			zap.String("path", r.URL.Path),
			zap.String("method", r.Method),
			zap.Error(parseErr),
		)
		http.Error(w, `{"error":"invalid proxy path"}`, http.StatusBadRequest)
		return
	}

	requestedPort, requestedPortErr := requestedPortFromQuery(r)
	if requestedPortErr != nil {
		metrics.RecordProxyError(environment, target, "invalid_upstream_port")
		logger.Warn(
			"proxy upstream_port validation failed",
			zap.String("path", r.URL.Path),
			zap.String("query", r.URL.RawQuery),
			zap.Error(requestedPortErr),
		)
		http.Error(w, `{"error":"invalid upstream_port query parameter"}`, http.StatusBadRequest)
		return
	}

	upstream, err := h.registry.Resolve(environment, target, requestedPort)
	if err != nil {
		switch err {
		case ErrNoTargetSpecified, ErrNoServicesAvailable:
			metrics.RecordProxyError(environment, target, "not_found")
			logger.Warn(
				"proxy route not discovered",
				zap.Error(err),
				zap.String("environment", environment),
				zap.String("target", target),
				zap.String("path", r.URL.Path),
				zap.String("query", r.URL.RawQuery),
			)
			http.Error(w, `{"error":"route not discovered for this environment and tool"}`, http.StatusNotFound)
		case ErrNoPortFound:
			metrics.RecordProxyError(environment, target, "no_http_port")
			logger.Warn(
				"proxy upstream port not found",
				zap.String("environment", environment),
				zap.String("target", target),
				zap.Int32("requested_port", requestedPort),
				zap.String("path", r.URL.Path),
			)
			http.Error(w, `{"error":"route not discovered for this environment and tool"}`, http.StatusNotFound)
		default:
			metrics.RecordProxyError(environment, target, "resolve_failed")
			logger.Error(
				"proxy upstream resolution failed",
				zap.Error(err),
				zap.String("environment", environment),
				zap.String("target", target),
				zap.String("path", r.URL.Path),
				zap.String("method", r.Method),
			)
			http.Error(w, `{"error":"failed to resolve upstream"}`, http.StatusBadGateway)
		}
		return
	}

	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	ctx := r.Context()
	var cancel context.CancelFunc
	if !isWebSocketRequest(r) && h.requestTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, h.requestTimeout)
		defer cancel()
	}

	proxyReq := r.WithContext(ctx)
	upstream.Path = combineUpstreamPath(upstream.Path, rewrittenPath)
	outCtx := context.WithValue(proxyReq.Context(), upstreamPathKey, upstream.Path)
	outCtx = context.WithValue(outCtx, routePrefixKey, routePrefix)
	proxyReq = proxyReq.WithContext(outCtx)
	proxyReq = cloneRequestForProxy(proxyReq, upstream.URL)

	proxyReq.Header.Set("X-Gateway-Environment", environment)
	proxyReq.Header.Set("X-Gateway-Target", target)

	recorder := &proxyResponseWriter{
		ResponseWriter: w,
		status:         0,
	}

	startedAt := time.Now()
	isWebSocket := isWebSocketRequest(r)
	if isWebSocket {
		metrics.UpdateProxyWebsocketConnections(environment, target, 1)
		defer metrics.UpdateProxyWebsocketConnections(environment, target, -1)
	}

	h.serveReverseProxy(recorder, proxyReq, upstream)
	requestDuration := time.Since(startedAt)

	status := recorder.status
	if status == 0 {
		status = http.StatusOK
	}
	metrics.RecordProxyRequest(environment, target, isWebSocket, status, requestDuration)
	if h.audit != nil {
		h.audit.Emit(r.Context(), audit.FromRequest(r, audit.Event{
			Type:        audit.EventProxyRequest,
			Outcome:     audit.OutcomeSuccess,
			Environment: environment,
			Tool:        target,
			Action:      "proxy",
			Status:      status,
			Metadata: map[string]any{
				"upstream_service": upstream.ServiceName,
				"upstream_target":  upstream.Target,
				"upstream_path":    upstream.Path,
				"websocket":        isWebSocket,
				"duration_ms":      requestDuration.Milliseconds(),
				"bytes":            recorder.size,
			},
		}))
	}

	logger.Info(
		"proxied request",
		zap.String("environment", environment),
		zap.String("target", target),
		zap.String("upstream_service", upstream.ServiceName),
		zap.String("upstream", upstream.URL.String()),
		zap.String("method", r.Method),
		zap.String("path", r.URL.Path),
		zap.String("upstream_path", upstream.Path),
		zap.Int("status", status),
		zap.Int64("bytes", recorder.size),
		zap.Duration("duration_ms", requestDuration),
	)
}

func (h *handler) serveReverseProxy(w http.ResponseWriter, r *http.Request, upstream Upstream) {
	rewritePath := getContextUpstreamPath(r.Context())
	proxy := h.buildReverseProxy(upstream, rewritePath, isWebSocketRequest(r), getContextRoutePrefix(r.Context()))
	proxy.ServeHTTP(w, r)
}

func (h *handler) buildReverseProxy(upstream Upstream, upstreamPath string, isWebSocket bool, routePrefix string) *httputil.ReverseProxy {
	parsedURL := cloneURL(upstream.URL)
	flushInterval := time.Duration(0)
	if isWebSocket {
		flushInterval = -1
	}

	director := func(req *http.Request) {
		originalHost := req.Host
		originalForwardedProto := req.Header.Get("X-Forwarded-Proto")
		req.URL.Scheme = parsedURL.Scheme
		req.URL.Host = parsedURL.Host
		req.Host = parsedURL.Host
		req.URL.Path = singleJoiningSlash(parsedURL.Path, upstreamPath)
		req.URL.RawPath = ""
		req.RequestURI = ""

		setForwardedHeaders(req, originalHost, originalForwardedProto)

		// Force uncompressed response so ModifyResponse can rewrite HTML body.
		// Only needed when we have a route prefix (tool proxy paths).
		if routePrefix != "" {
			req.Header.Set("Accept-Encoding", "identity")
		}
	}

	proxy := &httputil.ReverseProxy{
		Director:      director,
		Transport:     h.newTransport(),
		FlushInterval: flushInterval,
		BufferPool:    h.bufferPool,
		ModifyResponse: func(response *http.Response) error {
			if routePrefix == "" {
				return nil
			}
			reqHost := ""
			if response.Request != nil {
				reqHost = response.Request.Host
			}

			if value := response.Header.Get("Location"); value != "" {
				rewritten := rewriteLocationHeader(value, reqHost, routePrefix)
				if rewritten != "" {
					response.Header.Set("Location", rewritten)
				}
			}

			// Remove security headers that break proxied admin tools (phpMyAdmin, etc.)
			// by blocking inline scripts or restricting framing under a sub-path.
			response.Header.Del("Content-Security-Policy")
			response.Header.Del("Content-Security-Policy-Report-Only")
			response.Header.Del("X-Frame-Options")

			isSecureRequest := isSecureIncomingRequest(response.Request)
			if values, ok := response.Header["Set-Cookie"]; ok {
				rewrittenCookies := make([]string, 0, len(values))
				for _, cookieValue := range values {
					rewrittenCookies = append(
						rewrittenCookies,
						rewriteSetCookieHeaderWithDomain(cookieValue, routePrefix, h.adminToolsCookieDomain, isSecureRequest),
					)
				}
				response.Header["Set-Cookie"] = rewrittenCookies
			}

			if shouldRewriteHTMLResponse(routePrefix) && isHTMLResponse(response.Header.Get("Content-Type")) && !isCompressedResponse(response.Header.Get("Content-Encoding")) {
				rewrittenBody, err := rewriteHTMLResponse(response.Body, routePrefix)
				if err != nil {
					return err
				}
				if rewrittenBody != nil {
					response.Body = io.NopCloser(bytes.NewReader(rewrittenBody))
					response.ContentLength = int64(len(rewrittenBody))
					response.Header.Set("Content-Length", strconv.FormatInt(int64(len(rewrittenBody)), 10))
					response.Header.Del("Transfer-Encoding")
				}
			}

			return nil
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			requestLogger := logging.FromRequest(request, h.logger).With(
				zap.String("environment", upstream.Environment),
				zap.String("service_name", upstream.ServiceName),
				zap.Int32("upstream_port", upstream.Port),
				zap.Bool("websocket", isWebSocket),
			)
			requestLogger.Error("reverse proxy error",
				zap.Error(err),
				zap.String("upstream", upstream.Target),
				zap.String("path", request.URL.Path),
				zap.String("method", request.Method),
			)
			metrics.RecordProxyError(upstream.Environment, upstream.ServiceName, "upstream_request_failed")
			http.Error(writer, `{"error":"upstream service unavailable"}`, http.StatusBadGateway)
		},
	}
	return proxy
}

func (h *handler) newTransport() *http.Transport {
	return &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: h.dialTimeout, KeepAlive: h.keepAlive}).DialContext,
		MaxIdleConns:          h.maxIdleConns,
		MaxIdleConnsPerHost:   h.maxConnsPerHost,
		MaxConnsPerHost:       h.maxConnsPerHost,
		IdleConnTimeout:       h.idleConnTimeout,
		ResponseHeaderTimeout: h.responseHeaderTimeout,
	}
}

func (r *proxyResponseWriter) WriteHeader(statusCode int) {
	r.status = statusCode
	r.ResponseWriter.WriteHeader(statusCode)
}

func (r *proxyResponseWriter) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	n, err := r.ResponseWriter.Write(p)
	r.size += int64(n)
	return n, err
}

func (r *proxyResponseWriter) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *proxyResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := r.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("response writer does not support hijacking")
	}
	return hijacker.Hijack()
}

func (r *proxyResponseWriter) Push(target string, opts *http.PushOptions) error {
	pusher, ok := r.ResponseWriter.(http.Pusher)
	if !ok {
		return http.ErrNotSupported
	}
	return pusher.Push(target, opts)
}

func (p *proxyBufferPool) Get() []byte {
	if p == nil {
		return make([]byte, 32*1024)
	}
	bp, ok := p.pool.Get().(*[]byte)
	if !ok {
		return make([]byte, 32*1024)
	}
	return *bp
}

func (p *proxyBufferPool) Put(buf []byte) {
	if p == nil || len(buf) == 0 {
		return
	}
	p.pool.Put(&buf)
}

func ParsePath(rawPath, basePath string, options ...parsePathOption) (environmentName, target, rewrittenPath, routePrefix string, err error) {
	cfg := parsePathConfig{
		adminRouteMode: adminRouteModePathPrefix,
	}
	for _, option := range options {
		if option != nil {
			option(&cfg)
		}
	}
	cfg.adminRouteMode = normalizeAdminRouteMode(cfg.adminRouteMode)
	cfg.adminRouteHost = normalizeAdminRouteHost(cfg.adminRouteHost)
	return parsePathWithConfig(rawPath, basePath, cfg)
}

func parsePath(rawPath, basePath string) (environmentName, target, rewrittenPath, routePrefix string, err error) {
	return ParsePath(rawPath, basePath)
}

func parsePathWithConfig(rawPath, basePath string, cfg parsePathConfig) (environmentName, target, rewrittenPath, routePrefix string, err error) {
	if cfg.adminRouteMode == adminRouteModeSubdomain {
		environmentName, target, rewrittenPath, routePrefix, err = parsePathInSubdomainMode(rawPath, cfg)
		if err == nil {
			return environmentName, target, rewrittenPath, routePrefix, nil
		}
	}

	normalized := strings.TrimSpace(rawPath)
	if normalized == "" {
		return "", "", "", "", errors.New("path does not include environment and target")
	}

	normalized = strings.TrimSuffix(normalized, "/")
	if normalized == "" || normalized == "/" {
		return "", "", "", "", errors.New("path does not include environment and target")
	}
	normalized = strings.TrimPrefix(normalized, "/")

	trimmedByBase := false
	base := normalizePath(basePath)
	baseForTrim := strings.TrimPrefix(base, "/")
	if baseForTrim != "" && baseForTrim != "/" && strings.HasPrefix(normalized, baseForTrim) {
		candidate := strings.TrimPrefix(baseForTrim, "/")
		if strings.HasPrefix(normalized, candidate+"/") {
			normalized = strings.TrimPrefix(normalized, candidate+"/")
			trimmedByBase = true
		}
	}

	if normalized == "" {
		return "", "", "", "", errors.New("path does not include environment and target")
	}

	parts := strings.Split(normalized, "/")
	if len(parts) < 2 {
		return "", "", "", "", errors.New("path does not include environment and target")
	}

	left := strings.ToLower(strings.TrimSpace(parts[0]))
	right := strings.TrimSpace(parts[1])

	remainderOffset := 2
	if left == "admin-ui" {
		if len(parts) < 2 || right == "" {
			return "", "", "", "", errors.New("path does not include environment and target")
		}
		target = "admin"
		environmentName = right
		routePrefix = "/admin-ui/" + environmentName
	} else if left == "app" && len(parts) >= 3 && strings.ToLower(strings.TrimSpace(parts[1])) == "admin" {
		remainderOffset = 3
		environmentName = strings.TrimSpace(parts[2])
		if environmentName == "" {
			return "", "", "", "", errors.New("path does not include environment and target")
		}
		target = "admin"
		routePrefix = "/app/admin/" + environmentName
	} else if left == "proxy" && len(parts) >= 3 && isToolTarget(parts[1]) {
		remainderOffset = 3
		target = strings.ToLower(strings.TrimSpace(parts[1]))
		environmentName = strings.TrimSpace(parts[2])
		routePrefix = "/proxy/" + target + "/" + environmentName
	} else if left == string(environment.ServiceKindRabbitMQ) {
		target = string(environment.ServiceKindRabbitMQ)
		environmentName = right
		routePrefix = "/rabbitmq/" + environmentName
	} else if isToolTarget(left) {
		target = left
		environmentName = right
		routePrefix = "/" + parts[0] + "/" + parts[1]
	} else {
		environmentName = strings.TrimSpace(parts[0])
		target = right
		if trimmedByBase {
			routePrefix = "/" + strings.TrimSuffix(baseForTrim, "/") + "/" + parts[0] + "/" + parts[1]
		} else {
			routePrefix = "/" + parts[0] + "/" + parts[1]
		}
	}

	if environmentName == "" || target == "" {
		return "", "", "", "", errors.New("path does not include environment and target")
	}
	if err := validateProxySegment(environmentName); err != nil {
		return "", "", "", "", err
	}
	if err := validateProxySegment(target); err != nil {
		return "", "", "", "", err
	}

	rewrittenPath = "/"
	if len(parts) > remainderOffset {
		rewrittenPath = "/" + strings.Join(parts[remainderOffset:], "/")
	}
	if hasInvalidProxyPath(rewrittenPath) {
		return "", "", "", "", errors.New("path contains invalid characters")
	}

	if routePrefix == "" {
		routePrefix = "/" + parts[0] + "/" + parts[1]
	}

	routePrefix = strings.TrimSuffix(routePrefix, "/")

	return environmentName, target, rewrittenPath, routePrefix, nil
}

func validateProxySegment(value string) error {
	if !proxySegmentValidator.MatchString(strings.ToLower(strings.TrimSpace(value))) {
		return errors.New("invalid proxy segment")
	}
	return nil
}

func hasInvalidProxyPath(value string) bool {
	if value == "" {
		return false
	}
	if strings.Contains(value, "..") {
		return true
	}
	if strings.ContainsAny(value, "\r\n") {
		return true
	}
	lower := strings.ToLower(value)
	return strings.Contains(lower, "://") || strings.Contains(lower, "javascript:")
}

func isToolTarget(segment string) bool {
	switch strings.ToLower(strings.TrimSpace(segment)) {
	case string(environment.ServiceKindMySQL), string(environment.ServiceKindMongoDB), string(environment.ServiceKindRabbitMQ), string(environment.ServiceKindRedis):
		return true
	default:
		return false
	}
}

func getContextRoutePrefix(ctx context.Context) string {
	value, ok := ctx.Value(routePrefixKey).(string)
	if !ok || strings.TrimSpace(value) == "" {
		return ""
	}
	return strings.TrimSuffix(value, "/")
}

func rewriteLocationHeader(location, requestHost, routePrefix string) string {
	if routePrefix == "" || location == "" {
		return location
	}

	parsed, err := url.Parse(location)
	if err != nil {
		return location
	}

	hasPath := strings.HasPrefix(location, "/")
	if parsed.IsAbs() && parsed.Host != "" {
		if requestHost != "" && strings.EqualFold(parsed.Host, requestHost) {
			parsed.Scheme = ""
			parsed.Host = ""
		} else if parsed.Scheme == "" && strings.HasPrefix(location, "//") {
			parsed.Host = ""
		} else if isClusterInternalHost(parsed.Host) {
			// Upstream returned an absolute redirect to its own internal
			// cluster address (e.g. http://172.20.x.x:15672/login.html).
			// Strip the host so the browser stays on the gateway and the
			// path is rewritten below with routePrefix.
			parsed.Scheme = ""
			parsed.Host = ""
		} else {
			// Genuinely external URL (auth provider, CDN, etc.) — leave it
			// untouched so the browser can follow it correctly.
			return location
		}
	}

	path := parsed.EscapedPath()
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, routePrefix) {
		path = strings.TrimPrefix(path, "/")
		path = singleJoiningSlash(routePrefix, path)
	}
	if parsed.Fragment != "" && path == routePrefix {
		path = routePrefix + "/"
	}

	parsed.Path = path
	parsed.RawPath = ""

	if hasPath {
		return parsed.String()
	}
	return parsed.String()
}

func rewriteSetCookieHeader(cookieValue, routePrefix string, isSecure bool) string {
	return rewriteSetCookieHeaderWithDomain(cookieValue, routePrefix, "", isSecure)
}

func rewriteSetCookieHeaderWithDomain(cookieValue, routePrefix, adminToolsCookieDomain string, isSecure bool) string {
	if routePrefix == "" || cookieValue == "" {
		return cookieValue
	}

	parts := strings.Split(cookieValue, ";")
	if len(parts) == 0 {
		return cookieValue
	}

	updated := make([]string, 0, len(parts)+1)
	hasSecureAttr := false
	hasPathAttr := false
	parsedSameSite := ""
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}

		eqIdx := strings.IndexRune(trimmed, '=')
		if eqIdx < 0 {
			switch {
			case strings.EqualFold(trimmed, "secure"):
				hasSecureAttr = true
				updated = append(updated, "Secure")
			default:
				updated = append(updated, trimmed)
			}
			continue
		}

		key := strings.TrimSpace(trimmed[:eqIdx])
		value := strings.TrimSpace(trimmed[eqIdx+1:])
		switch strings.ToLower(key) {
		case "path":
			hasPathAttr = true
			updated = append(updated, "Path="+routePrefix)
		case "domain":
			rewrittenDomain := rewriteCookieDomain(value, routePrefix, adminToolsCookieDomain)
			if rewrittenDomain == "" {
				updated = append(updated, "Domain="+value)
			} else {
				updated = append(updated, "Domain="+rewrittenDomain)
			}
		case "samesite":
			parsedSameSite = strings.Trim(strings.TrimSpace(value), "\"")
			updated = append(updated, "SameSite="+normalizeSameSite(parsedSameSite))
		default:
			updated = append(updated, trimmed)
		}
	}

	if parsedSameSite != "" {
		if strings.EqualFold(parsedSameSite, "none") && isSecure && !hasSecureAttr {
			updated = append(updated, "Secure")
		}
	}

	if !hasPathAttr {
		updated = append(updated, "Path="+routePrefix)
	}

	return strings.Join(updated, "; ")
}

func rewriteCookieDomain(value, routePrefix, adminToolsCookieDomain string) string {
	if !isAdminRouteProxy(routePrefix) {
		return strings.TrimSpace(strings.Trim(value, "\"'"))
	}

	trimmed := strings.TrimSpace(strings.Trim(value, "\"'"))
	if trimmed == "" {
		return ""
	}

	lower := strings.ToLower(strings.TrimPrefix(trimmed, "."))
	if !hasAdminDomainPattern(lower) {
		return trimmed
	}

	return adminToolsCookieDomain
}

func hasAdminDomainPattern(value string) bool {
	return strings.HasPrefix(strings.TrimSpace(strings.ToLower(value)), "admin.")
}

func isAdminRouteProxy(routePrefix string) bool {
	return strings.HasPrefix(routePrefix, "/admin-ui/") || strings.HasPrefix(routePrefix, "/app/admin/")
}

// isClusterInternalHost returns true for hosts that are internal to the
// cluster: raw IP addresses and *.cluster.local names. Redirects from
// these hosts can be safely re-based under the gateway's routePrefix.
// Genuinely external hosts (auth.example.com, CDNs, …) must NOT be
// rewritten so the browser can follow them to the correct destination.
func isClusterInternalHost(host string) bool {
	h := host
	if stripped, _, err := net.SplitHostPort(host); err == nil {
		h = stripped
	}
	if h == "" {
		return false
	}
	if net.ParseIP(h) != nil {
		return true
	}
	lower := strings.ToLower(h)
	return strings.HasSuffix(lower, ".cluster.local") || strings.HasSuffix(lower, ".svc")
}

func normalizeSameSite(value string) string {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "strict":
		return "Strict"
	case "lax":
		return "Lax"
	case "none":
		return "None"
	default:
		if value == "" {
			return "Lax"
		}
		return value
	}
}

func isSecureIncomingRequest(req *http.Request) bool {
	if req == nil {
		return false
	}
	if req.TLS != nil {
		return true
	}
	if strings.EqualFold(req.Header.Get("X-Forwarded-Proto"), "https") {
		return true
	}
	return false
}

func shouldRewriteHTMLResponse(routePrefix string) bool {
	return strings.TrimSpace(routePrefix) != ""
}

func isHTMLResponse(contentType string) bool {
	lower := strings.ToLower(strings.TrimSpace(contentType))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, "text/html") || strings.Contains(lower, "application/xhtml+xml")
}

func isCompressedResponse(contentEncoding string) bool {
	if contentEncoding == "" {
		return false
	}
	encoding := strings.ToLower(contentEncoding)
	return strings.Contains(encoding, "gzip") || strings.Contains(encoding, "deflate") || strings.Contains(encoding, "br")
}

func rewriteHTMLResponse(body io.ReadCloser, routePrefix string) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	defer body.Close()

	original, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	if len(original) == 0 || len(original) > maxHTMLRewriteBytes {
		return original, nil
	}

	rewrittenString := rewriteHTMLString(string(original), routePrefix)
	return []byte(rewrittenString), nil
}

func rewriteHTMLString(html, routePrefix string) string {
	if html == "" || routePrefix == "" {
		return html
	}
	out := injectBaseHrefIfMissing(html, routePrefix)
	out = rewriteBaseHref(out, routePrefix)
	out = rewriteGenericHTMLAttributes(out, routePrefix)
	out = rewriteSrcsetURLs(out, routePrefix)
	out = rewriteCSSURLs(out, routePrefix)
	out = rewritePMAAbsoluteURI(out, routePrefix)
	return out
}

func injectBaseHrefIfMissing(html, routePrefix string) string {
	if htmlBaseHrefExistsRe.MatchString(html) {
		return html
	}
	loc := htmlHeadTagRe.FindStringIndex(html)
	if loc == nil {
		return html
	}
	tag := fmt.Sprintf(`<base href="%s/">`, routePrefix)
	return html[:loc[1]] + tag + html[loc[1]:]
}

func rewritePMAAbsoluteURI(html, routePrefix string) string {
	rewriteURI := func(value string) string {
		rewritten := rewriteAppURL(value, routePrefix)
		if rewritten == value {
			return value
		}
		if !strings.HasSuffix(rewritten, "/") {
			rewritten += "/"
		}
		return rewritten
	}
	html = pmaAbsURIAssignRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := pmaAbsURIAssignRe.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		rewritten := rewriteURI(sub[3])
		if rewritten == sub[3] {
			return match
		}
		return sub[1] + sub[2] + rewritten
	})
	return pmaAbsURISetRe.ReplaceAllStringFunc(html, func(match string) string {
		sub := pmaAbsURISetRe.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		rewritten := rewriteURI(sub[3])
		if rewritten == sub[3] {
			return match
		}
		return sub[1] + sub[2] + rewritten
	})
}

func rewriteBaseHref(html, routePrefix string) string {
	baseHrefPattern := regexp.MustCompile(`(?i)(<base\b[^>]*\bhref\s*=\s*)(["'])(/[^"'>]*)`)
	return baseHrefPattern.ReplaceAllStringFunc(html, func(match string) string {
		sub := baseHrefPattern.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		prefix := sub[1]
		quote := sub[2]
		value := strings.TrimSpace(sub[3])
		if value == "" {
			return match
		}
		if strings.Contains(value, "://") {
			return match
		}
		rewrittenValue := rewriteAppURL(value, routePrefix)
		return prefix + quote + rewrittenValue
	})
}

func rewriteGenericHTMLAttributes(html, routePrefix string) string {
	html = htmlAttributeURLRewriter.ReplaceAllStringFunc(html, func(match string) string {
		sub := htmlAttributeURLRewriter.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		prefix, quote, value := sub[1], sub[2], sub[3]
		if value == "" {
			return match
		}
		rewrittenValue := rewriteAppURL(value, routePrefix)
		if rewrittenValue == value {
			return match
		}
		return prefix + quote + rewrittenValue
	})

	return htmlAttributeURLUnquoted.ReplaceAllStringFunc(html, func(match string) string {
		sub := htmlAttributeURLUnquoted.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		prefix := sub[1]
		value := strings.TrimSpace(sub[2])
		if value == "" {
			return match
		}
		rewrittenValue := rewriteAppURL(value, routePrefix)
		if rewrittenValue == value {
			return match
		}
		return prefix + rewrittenValue
	})
}

func rewriteCSSURLs(html, routePrefix string) string {
	return htmlCSSURLRewriter.ReplaceAllStringFunc(html, func(match string) string {
		sub := htmlCSSURLRewriter.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		quoted := ""
		value := ""
		switch {
		case sub[1] != "":
			quoted = `"`
			value = strings.Trim(sub[1], `"`)
		case sub[2] != "":
			quoted = "'"
			value = strings.Trim(sub[2], "'")
		case sub[3] != "":
			value = strings.TrimSpace(sub[3])
		default:
			return match
		}
		if value == "" {
			return match
		}
		rewrittenValue := rewriteAppURL(value, routePrefix)
		if rewrittenValue == value {
			return match
		}
		return "url(" + quoted + rewrittenValue + quoted + ")"
	})
}

func rewriteSrcsetURLs(html, routePrefix string) string {
	html = htmlSrcSetURLRewriter.ReplaceAllStringFunc(html, func(match string) string {
		sub := htmlSrcSetURLRewriter.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		prefix := sub[1]
		quote := sub[2]
		value := sub[3]

		items := strings.Split(value, ",")
		for i, item := range items {
			entry := strings.TrimSpace(item)
			if entry == "" {
				continue
			}

			parts := strings.Fields(entry)
			if len(parts) == 0 {
				continue
			}
			parts[0] = rewriteAppURL(parts[0], routePrefix)
			items[i] = strings.Join(parts, " ")
		}

		return prefix + quote + strings.Join(items, ", ")
	})

	return htmlSrcSetURLUnquoted.ReplaceAllStringFunc(html, func(match string) string {
		sub := htmlSrcSetURLUnquoted.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		prefix := sub[1]
		value := sub[2]

		items := strings.Split(value, ",")
		for i, item := range items {
			entry := strings.TrimSpace(item)
			if entry == "" {
				continue
			}

			parts := strings.Fields(entry)
			if len(parts) == 0 {
				continue
			}
			parts[0] = rewriteAppURL(parts[0], routePrefix)
			items[i] = strings.Join(parts, " ")
		}

		return prefix + strings.Join(items, ", ")
	})
}

func rewriteAppURL(rawPath, routePrefix string) string {
	value := strings.TrimSpace(rawPath)
	if value == "" {
		return value
	}
	if strings.HasPrefix(value, "#") {
		return value
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") || strings.HasPrefix(lower, "tel:") {
		return value
	}
	if strings.HasPrefix(value, "//") {
		return value
	}
	if strings.Contains(value, "://") {
		return value
	}
	if !strings.HasPrefix(value, "/") {
		return value
	}
	if strings.HasPrefix(value, routePrefix+"/") || value == routePrefix {
		return value
	}
	return singleJoiningSlash(routePrefix, strings.TrimPrefix(value, "/"))
}

func combineUpstreamPath(basePath, requestPath string) string {
	if basePath == "" {
		basePath = "/"
	}
	if requestPath == "" || requestPath == "/" {
		return normalizeUpstreamPath(basePath)
	}
	return singleJoiningSlash(basePath, requestPath)
}

func normalizeUpstreamPath(rawPath string) string {
	pathValue := strings.TrimSpace(rawPath)
	if pathValue == "" {
		return "/"
	}
	if pathValue == "/" {
		return "/"
	}
	if !strings.HasPrefix(pathValue, "/") {
		pathValue = "/" + pathValue
	}
	return path.Clean(pathValue)
}

func requestedPortFromQuery(r *http.Request) (int32, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("upstream_port"))
	if raw == "" {
		return 0, nil
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return 0, errors.New("invalid upstream_port")
	}
	return int32(port), nil
}

func setForwardedHeaders(req *http.Request, originalHost, originalForwardedProto string) {
	clientIP, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		clientIP = req.RemoteAddr
	}

	existingForwardedFor := req.Header.Values("X-Forwarded-For")
	if len(existingForwardedFor) == 0 {
		req.Header.Set("X-Forwarded-For", clientIP)
	} else {
		existingForwardedFor = append(existingForwardedFor, clientIP)
		req.Header.Del("X-Forwarded-For")
		for _, h := range existingForwardedFor {
			req.Header.Add("X-Forwarded-For", h)
		}
	}
	if strings.TrimSpace(originalHost) == "" {
		originalHost = req.Host
	}
	req.Header.Set("X-Forwarded-Host", originalHost)

	if strings.TrimSpace(originalForwardedProto) != "" {
		req.Header.Set("X-Forwarded-Proto", originalForwardedProto)
	} else if req.TLS != nil {
		req.Header.Set("X-Forwarded-Proto", "https")
	} else {
		req.Header.Set("X-Forwarded-Proto", "http")
	}
	req.Header.Set("X-Real-IP", clientIP)
	req.Header.Set("X-Forwarded-Server", "admin-gateway")
}

func isWebSocketRequest(r *http.Request) bool {
	upgrade := strings.ToLower(r.Header.Get("Upgrade"))
	connection := strings.ToLower(r.Header.Get("Connection"))
	return strings.Contains(connection, "upgrade") && strings.Contains(upgrade, "websocket")
}

func normalizePath(v string) string {
	if v == "" {
		return "/api/proxy"
	}
	if !strings.HasPrefix(v, "/") {
		return "/" + v
	}
	return v
}

func getContextUpstreamPath(ctx context.Context) string {
	upstreamPath, ok := ctx.Value(upstreamPathKey).(string)
	if !ok {
		return "/"
	}
	return upstreamPath
}

func singleJoiningSlash(a, b string) string {
	if a == "" {
		a = "/"
	}
	if a == "/" {
		return path.Clean("/" + strings.TrimLeft(b, "/"))
	}
	return path.Clean(a + "/" + strings.TrimLeft(b, "/"))
}

func cloneURL(u *url.URL) *url.URL {
	clone := *u
	return &clone
}

func cloneRequestForProxy(r *http.Request, target *url.URL) *http.Request {
	out := r.Clone(r.Context())
	out.URL.Scheme = target.Scheme
	out.URL.Host = target.Host
	out.URL.Path = r.URL.Path
	out.URL.RawPath = r.URL.RawPath
	out.RequestURI = ""
	out.Header = make(http.Header, len(r.Header))
	for key, values := range r.Header {
		copied := append([]string(nil), values...)
		out.Header[key] = copied
	}
	return out
}
