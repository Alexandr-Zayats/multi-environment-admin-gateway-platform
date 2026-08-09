package security

import (
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
	xrate "golang.org/x/time/rate"
)

const (
	defaultRateLimitWindow = time.Minute
)

type MiddlewareConfig struct {
	Enabled              bool
	TrustedOrigins       []string
	RequireOrigin        bool
	BypassNoOrigin       bool
	MaxHeaderNameLength  int
	MaxHeaderValueLength int
	CSP                  string
	FrameOptions         string
	ReferrerPolicy       string
	PermissionsPolicy    string
	ContentTypeNoSniff   bool
	HSTSSeconds          int
	RateLimit            RateLimitConfig
}

type RateLimitConfig struct {
	Enabled           bool
	RequestsPerMinute int
	Burst             int
}

type Middleware interface {
	Handler(http.Handler) http.Handler
}

type securityHeaders struct {
	cfg MiddlewareConfig
}

func SecurityHeaders(cfg MiddlewareConfig) func(http.Handler) http.Handler {
	cfg = sanitizeMiddlewareConfig(cfg)
	h := &securityHeaders{cfg: cfg}
	return h.Middleware
}

func (h *securityHeaders) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.cfg.Enabled {
			setSecurityHeader(w, "X-Frame-Options", h.cfg.FrameOptions)
			setSecurityHeader(w, "Referrer-Policy", h.cfg.ReferrerPolicy)
			setSecurityHeader(w, "Permissions-Policy", h.cfg.PermissionsPolicy)
			setSecurityHeader(w, "Content-Security-Policy", cspForPath(h.cfg.CSP, r.URL.Path))
			if h.cfg.ContentTypeNoSniff {
				setSecurityHeader(w, "X-Content-Type-Options", "nosniff")
			}
			if h.cfg.HSTSSeconds > 0 {
				setSecurityHeader(w, "Strict-Transport-Security", "max-age="+strconv.Itoa(h.cfg.HSTSSeconds)+"; includeSubDomains; preload")
			}
			setSecurityHeader(w, "Cross-Origin-Resource-Policy", "same-site")
			setSecurityHeader(w, "X-DNS-Prefetch-Control", "off")
			w.Header().Del("Server")
		}

		next.ServeHTTP(w, r)
	})
}

type headerSanitizer struct {
	cfg    MiddlewareConfig
	logger *zap.Logger
}

func SanitizeHeaders(cfg MiddlewareConfig, logger *zap.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = zap.NewNop()
	}
	cfg = sanitizeMiddlewareConfig(cfg)
	h := &headerSanitizer{cfg: cfg, logger: logger}
	return h.middleware
}

func (h *headerSanitizer) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.cfg.Enabled {
			next.ServeHTTP(w, r)
			return
		}

		if err := validateIncomingHeaders(r.Header, h.cfg); err != nil {
			h.logger.Warn("invalid request header", zap.Error(err), zap.String("remote_addr", r.RemoteAddr))
			http.Error(w, `{"error":"invalid request headers"}`, http.StatusBadRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type csrfByOrigin struct {
	cfg    MiddlewareConfig
	logger *zap.Logger
}

func OriginValidation(cfg MiddlewareConfig, logger *zap.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = zap.NewNop()
	}
	cfg = sanitizeMiddlewareConfig(cfg)
	h := &csrfByOrigin{cfg: cfg, logger: logger}
	return h.middleware
}

func (h *csrfByOrigin) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.cfg.Enabled || !isStateChangingMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}

		if h.cfg.RequireOrigin {
			if err := h.ensureSafeOrigin(r); err != nil {
				h.logger.Warn("origin validation failed", zap.Error(err), zap.String("path", r.URL.Path), zap.String("method", r.Method), zap.String("origin", r.Header.Get("Origin")))
				http.Error(w, `{"error":"request origin not allowed"}`, http.StatusForbidden)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

func (h *csrfByOrigin) ensureSafeOrigin(r *http.Request) error {
	originHeader := strings.TrimSpace(r.Header.Get("Origin"))
	refererHeader := strings.TrimSpace(r.Header.Get("Referer"))

	if originHeader == "" && refererHeader == "" {
		if h.cfg.BypassNoOrigin {
			return nil
		}
		return &securityError{message: "origin header required for state-changing request"}
	}

	if originHeader != "" {
		parsed, err := url.Parse(originHeader)
		if err != nil {
			return err
		}
		return validateOriginHost(r.Host, parsed.Hostname(), h.cfg.TrustedOrigins)
	}

	if refererHeader == "" {
		return &securityError{message: "invalid referer"}
	}

	parsed, err := url.Parse(refererHeader)
	if err != nil {
		return err
	}

	return validateOriginHost(r.Host, parsed.Hostname(), h.cfg.TrustedOrigins)
}

type rateLimiter struct {
	cfg         MiddlewareConfig
	logger      *zap.Logger
	mu          sync.RWMutex
	limiters    map[string]*rateState
	requestsPer time.Duration
}

type rateState struct {
	limiter *xrate.Limiter
}

func RateLimit(cfg MiddlewareConfig, logger *zap.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = zap.NewNop()
	}
	cfg = sanitizeMiddlewareConfig(cfg)

	if !cfg.Enabled || !cfg.RateLimit.Enabled {
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { next.ServeHTTP(w, r) })
		}
	}

	requestsPer := defaultRateLimitWindow
	if cfg.RateLimit.RequestsPerMinute > 0 {
		requestsPer = time.Minute / time.Duration(cfg.RateLimit.RequestsPerMinute)
	}

	rl := &rateLimiter{
		cfg:         cfg,
		logger:      logger,
		limiters:    map[string]*rateState{},
		requestsPer: requestsPer,
	}
	return rl.middleware
}

func (r *rateLimiter) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !r.cfg.Enabled || !r.cfg.RateLimit.Enabled {
			next.ServeHTTP(w, req)
			return
		}

		key := normalizeRateLimitKey(req.RemoteAddr)
		limiter := r.getLimiter(key)
		if !limiter.Allow() {
			r.logger.Warn("rate limit exceeded", zap.String("key", key))
			w.Header().Set("Retry-After", "10")
			http.Error(w, `{"error":"rate limit exceeded"}`, http.StatusTooManyRequests)
			return
		}

		next.ServeHTTP(w, req)
	})
}

func (r *rateLimiter) getLimiter(key string) *xrate.Limiter {
	r.mu.Lock()
	defer r.mu.Unlock()

	state, ok := r.limiters[key]
	if ok {
		return state.limiter
	}

	newState := &rateState{limiter: xrate.NewLimiter(xrate.Every(r.requestsPer), sanitizeBurst(r.cfg.RateLimit.Burst))}
	r.limiters[key] = newState
	return newState.limiter
}

func sanitizeMiddlewareConfig(cfg MiddlewareConfig) MiddlewareConfig {
	if cfg.MaxHeaderNameLength <= 0 {
		cfg.MaxHeaderNameLength = 128
	}
	if cfg.MaxHeaderValueLength <= 0 {
		cfg.MaxHeaderValueLength = 8192
	}
	if cfg.CSP == "" {
		cfg.CSP = "default-src 'self'; base-uri 'self'; frame-ancestors 'none'; object-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'"
	}
	if cfg.FrameOptions == "" {
		cfg.FrameOptions = "DENY"
	}
	if cfg.ReferrerPolicy == "" {
		cfg.ReferrerPolicy = "no-referrer"
	}
	if cfg.PermissionsPolicy == "" {
		cfg.PermissionsPolicy = "accelerometer=(),autoplay=(),camera=(),geolocation=(),gyroscope=(),magnetometer=(),microphone=(),payment=(),usb=()"
	}
	if cfg.RateLimit.RequestsPerMinute <= 0 {
		cfg.RateLimit.RequestsPerMinute = 300
	}
	if cfg.RateLimit.Burst <= 0 {
		cfg.RateLimit.Burst = 120
	}
	if cfg.RateLimit.Burst < cfg.RateLimit.RequestsPerMinute/10 {
		cfg.RateLimit.Burst = cfg.RateLimit.RequestsPerMinute / 10
	}
	if cfg.HSTSSeconds < 0 {
		cfg.HSTSSeconds = 0
	}
	return cfg
}

func sanitizeBurst(value int) int {
	if value <= 0 {
		return 1
	}
	return value
}

var allowedHeaderNameRegexp = regexp.MustCompile(`(?i)^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)

func validateIncomingHeaders(header http.Header, cfg MiddlewareConfig) error {
	for key, values := range header {
		if len(key) == 0 {
			return &securityError{message: "empty header name"}
		}
		if len(key) > cfg.MaxHeaderNameLength {
			return &securityError{message: "header name too long"}
		}
		if !allowedHeaderNameRegexp.MatchString(key) {
			return &securityError{message: "invalid header name"}
		}

		for _, value := range values {
			if len(value) > cfg.MaxHeaderValueLength {
				return &securityError{message: "header value too long"}
			}
			if strings.ContainsAny(value, "\r\n") {
				return &securityError{message: "invalid header value"}
			}
			for _, char := range value {
				if char < 0x20 || char == 0x7f {
					if char != '\t' {
						return &securityError{message: "invalid header character"}
					}
				}
			}
		}
	}
	return nil
}

func isStateChangingMethod(method string) bool {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return false
	default:
		return true
	}
}

func validateOriginHost(hostHeader, candidateHost string, trustedOrigins []string) error {
	hostHeader = strings.ToLower(strings.TrimSpace(hostHeader))
	candidateHost = strings.ToLower(strings.TrimSpace(candidateHost))

	if candidateHost == "" {
		return &securityError{message: "missing origin host"}
	}

	hostWithoutPort := strings.ToLower(strings.TrimSpace(strings.Split(hostHeader, ":")[0]))
	if hostWithoutPort == "" {
		return &securityError{message: "missing request host"}
	}

	if candidateHost == hostWithoutPort {
		return nil
	}

	for _, allowed := range trustedOrigins {
		allowed = strings.ToLower(strings.TrimSpace(allowed))
		if allowed == "" {
			continue
		}
		if allowed == candidateHost {
			return nil
		}
		if strings.HasPrefix(allowed, "*.") {
			domain := strings.TrimPrefix(allowed, "*.")
			if candidateHost == domain || strings.HasSuffix(candidateHost, "."+domain) {
				return nil
			}
		}
	}

	return &securityError{message: "origin host is not trusted"}
}

func setSecurityHeader(w http.ResponseWriter, key, value string) {
	w.Header().Set(key, value)
}

func cspForPath(csp, requestPath string) string {
	if strings.HasPrefix(requestPath, "/api/admin/mysql/console/") {
		csp = addCSPSource(csp, "script-src", "'unsafe-inline'")
		return addCSPSource(csp, "script-src", "'unsafe-eval'")
	}
	if !strings.HasPrefix(requestPath, "/rabbitmq/") {
		return csp
	}
	return addCSPSource(csp, "script-src", "'unsafe-eval'")
}

func addCSPSource(csp, directive, source string) string {
	directives := strings.Split(csp, ";")
	for i, rawDirective := range directives {
		fields := strings.Fields(rawDirective)
		if len(fields) == 0 || fields[0] != directive {
			continue
		}
		for _, field := range fields[1:] {
			if field == source {
				return csp
			}
		}
		fields = append(fields, source)
		directives[i] = " " + strings.Join(fields, " ")
		return strings.Join(directives, ";")
	}
	if strings.TrimSpace(csp) == "" {
		return directive + " " + source
	}
	return strings.TrimRight(csp, " ;") + "; " + directive + " " + source
}

func normalizeRateLimitKey(remoteAddr string) string {
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}

	parts := strings.Split(remoteAddr, ":")
	if len(parts) == 0 {
		return "unknown"
	}
	if len(parts) == 1 {
		return strings.TrimSpace(parts[0])
	}
	return strings.Join(parts[:len(parts)-1], ":")
}

// securityError intentionally avoids importing additional public types.
type securityError struct {
	message string
}

func (e *securityError) Error() string {
	return e.message
}
