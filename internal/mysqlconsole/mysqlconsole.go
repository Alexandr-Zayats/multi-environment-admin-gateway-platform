package mysqlconsole

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/console"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	logging "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/logging"
	secretbroker "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/secretbroker"
	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	kubernetes "k8s.io/client-go/kubernetes"
)

const (
	phpMyAdminServicePort   int32 = 80
	phpMyAdminTargetPort    int32 = 80
	mysqlSessionCookie            = "mysql_token"
	phpMyAdminCSRFCookie          = "mysql_pma_token"
	phpMyAdminSessionINI          = "zz-admin-gateway-session.ini"
	phpMyAdminValidatorShim       = "admin-gateway-validator-shim.js"
	phpMyAdminPMADB               = "phpmyadmin"
	mysqlRootPasswordKey          = "mysql-root-password"
)

type getSecretFunc func(namespace, name string) (*corev1.Secret, error)
type listServicesFunc func(environment string) []environment.Service

type session struct {
	Environment string    `json:"environment"`
	MySQLHost   string    `json:"mysqlHost"`
	ExpiresAt   time.Time `json:"expiresAt"`
	LastAccess  time.Time `json:"lastAccess"`
}

type Handler struct {
	console.SpawnedBase
	cfg          config.MySQLConsoleConfig
	listServices listServicesFunc
	getSecret    getSecretFunc
	secretBroker *secretbroker.Broker
	nameTemplate *template.Template
}

type mysqlCredentials struct {
	Username        string
	Password        string
	StorageUsername string
	StoragePassword string
}

type LaunchResponse struct {
	URL         string `json:"url"`
	Environment string `json:"environment"`
	Server      string `json:"server"`
	ExpiresAt   string `json:"expiresAt"`
}

type Config struct {
	ConsoleConfig config.MySQLConsoleConfig
	ListServices  listServicesFunc
	GetSecret     getSecretFunc
	SecretBroker  *secretbroker.Broker
	SessionStore  sessionstore.Store
	Logger        *zap.Logger
	Kubernetes    kubernetes.Interface
}

func New(cfg Config) (*Handler, error) {
	if strings.TrimSpace(cfg.ConsoleConfig.Image) == "" {
		return nil, fmt.Errorf("mysql_console.image is required (phpmyadmin_service is no longer supported, gateway now spawns phpMyAdmin pods directly)")
	}
	if cfg.Kubernetes == nil {
		return nil, fmt.Errorf("mysql console requires kubernetes client")
	}

	sessionTTL := 10 * time.Minute
	if cfg.ConsoleConfig.SessionTTL != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.SessionTTL)
		if err != nil {
			return nil, fmt.Errorf("invalid mysql_console.session_ttl: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mysql_console.session_ttl must be positive")
		}
		sessionTTL = parsed
	}

	idleTimeout := 15 * time.Minute
	if cfg.ConsoleConfig.IdleTimeout != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.IdleTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid mysql_console.idle_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mysql_console.idle_timeout must be positive")
		}
		idleTimeout = parsed
	}

	cleanupInterval := 30 * time.Second
	if cfg.ConsoleConfig.CleanupInterval != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.CleanupInterval)
		if err != nil {
			return nil, fmt.Errorf("invalid mysql_console.cleanup_interval: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mysql_console.cleanup_interval must be positive")
		}
		cleanupInterval = parsed
	}

	readinessTimeout := 60 * time.Second
	if cfg.ConsoleConfig.ReadinessTimeout != "" {
		parsed, err := time.ParseDuration(cfg.ConsoleConfig.ReadinessTimeout)
		if err != nil {
			return nil, fmt.Errorf("invalid mysql_console.readiness_timeout: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("mysql_console.readiness_timeout must be positive")
		}
		readinessTimeout = parsed
	}

	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	var parsedTemplate *template.Template
	if cfg.ConsoleConfig.SecretNameTemplate != "" {
		tmpl, err := template.New("mysql_secret_name").Parse(cfg.ConsoleConfig.SecretNameTemplate)
		if err != nil {
			return nil, fmt.Errorf("invalid mysql_console.secret_name_template: %w", err)
		}
		parsedTemplate = tmpl
	}
	if cfg.ConsoleConfig.Enabled &&
		strings.TrimSpace(cfg.ConsoleConfig.SecretName) == "" &&
		strings.TrimSpace(cfg.ConsoleConfig.SecretNameTemplate) == "" {
		logger.Warn("mysql_console: no secret_name or secret_name_template configured; Open MySQL will return 424 for all environments")
	}

	return &Handler{
		cfg:          cfg.ConsoleConfig,
		listServices: cfg.ListServices,
		getSecret:    cfg.GetSecret,
		secretBroker: cfg.SecretBroker,
		nameTemplate: parsedTemplate,
		SpawnedBase: console.SpawnedBase{
			K8s:                cfg.Kubernetes,
			Logger:             logger,
			SessionStore:       nonNilSessionStore(cfg.SessionStore),
			Instances:          map[string]*console.Instance{},
			SessionTTL:         sessionTTL,
			IdleTimeout:        idleTimeout,
			CleanupInterval:    cleanupInterval,
			ReadinessTimeout:   readinessTimeout,
			TerminationTimeout: 10 * time.Second,
			SessionPrefix:      mysqlSessionPrefix,
			ReadyErrorPrefix:   "mysql console",
		},
	}, nil
}

func (h *Handler) Start(ctx context.Context) {
	h.SpawnedBase.Start(ctx, h.cleanupInactive)
}

func (h *Handler) CreateLaunchHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "mysql console is disabled")
		return
	}

	if h.listServices == nil {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "mysql console is unavailable")
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		console.ErrorResponse(w, http.StatusBadRequest, "environment is required")
		return
	}
	if !h.hasCredentialConfig() || (h.getSecret == nil && h.secretBroker == nil) {
		mysqlCredentialsErrorResponse(w)
		return
	}

	token, err := console.NewToken()
	if err != nil {
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to create mysql console session")
		return
	}

	inst, err := h.ensureInstance(r.Context(), environmentName)
	if err != nil {
		logger.Warn("mysql console launch failed", zap.Error(err), zap.String("environment", environmentName))
		switch {
		case errors.Is(err, errNoMysqlService):
			console.ErrorResponse(w, http.StatusNotFound, err.Error())
		case errors.Is(err, errNoSecretName), errors.Is(err, errNoCredentials):
			mysqlCredentialsErrorResponse(w)
		default:
			console.ErrorResponse(w, http.StatusServiceUnavailable, "mysql console is unavailable")
		}
		return
	}

	now := time.Now().UTC()
	session := session{
		Environment: environmentName,
		MySQLHost:   inst.Host,
		ExpiresAt:   now.Add(h.SessionTTL),
		LastAccess:  now,
	}
	if err := h.storeSession(r.Context(), token, session); err != nil {
		logger.Warn("failed to store mysql console session", zap.Error(err), zap.String("environment", environmentName))
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to create mysql console session")
		return
	}

	response := LaunchResponse{
		URL:         "/api/admin/mysql/console/" + url.PathEscape(environmentName) + "/proxy/?token=" + url.QueryEscape(token),
		Environment: environmentName,
		Server:      inst.Host,
		ExpiresAt:   session.ExpiresAt.UTC().Format(time.RFC3339),
	}

	logger.Info(
		"created mysql console launch session",
		zap.String("environment", environmentName),
		zap.String("instance", inst.Deployment),
		zap.String("mysqlHost", inst.Host),
	)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		console.ErrorResponse(w, http.StatusInternalServerError, "failed to encode response")
	}
}

func mysqlCredentialsErrorResponse(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusFailedDependency)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": "mysql credentials not available",
		"hint":  "configure mysql_console.secret_name or mysql_console.secret_name_template in gateway config",
	})
}

func (h *Handler) ProxyHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		console.ErrorResponse(w, http.StatusServiceUnavailable, "mysql console is disabled")
		return
	}

	routePrefix := "/api/admin/mysql/console/" + url.PathEscape(environmentName) + "/proxy"

	queryToken := strings.TrimSpace(r.URL.Query().Get("token"))
	if isInvalidPhpMyAdminToken(queryToken) {
		queryToken = ""
	}
	rawToken := queryToken
	if rawToken != "" {
		if _, ok := h.getSession(rawToken); !ok {
			if cookie, cookieErr := r.Cookie(mysqlSessionCookie); cookieErr == nil {
				rawToken = strings.TrimSpace(cookie.Value)
				queryToken = ""
			}
		}
	}
	if rawToken == "" {
		if cookie, cookieErr := r.Cookie(mysqlSessionCookie); cookieErr == nil {
			rawToken = strings.TrimSpace(cookie.Value)
		}
	}
	gatewayToken := ""
	var inst *console.Instance
	var err error
	if rawToken == "" {
		var ok bool
		inst, ok = h.GetInstance(environmentName)
		if !ok {
			console.ErrorResponse(w, http.StatusBadRequest, "token is required")
			return
		}
	} else {
		storedSession, ok := h.getSession(rawToken)
		if !ok {
			var instanceOK bool
			inst, instanceOK = h.GetInstance(environmentName)
			if !instanceOK {
				console.ErrorResponse(w, http.StatusUnauthorized, "invalid or expired token")
				return
			}
		} else {
			if storedSession.Environment != environmentName {
				console.ErrorResponse(w, http.StatusForbidden, "token environment mismatch")
				return
			}

			inst, err = h.ensureInstance(r.Context(), environmentName)
			if err != nil {
				logger.Warn("mysql console proxy bootstrap failed", zap.Error(err), zap.String("environment", environmentName))
				console.ErrorResponse(w, http.StatusServiceUnavailable, "mysql console is unavailable")
				return
			}
			gatewayToken = rawToken
			h.touchSession(rawToken)
			if queryToken != "" {
				setMySQLSessionCookie(w, routePrefix, rawToken, h.SessionTTL)
				clean := *r.URL
				if clean.Path == routePrefix {
					clean.Path = routePrefix + "/"
				}
				query := clean.Query()
				query.Del("token")
				clean.RawQuery = query.Encode()
				http.Redirect(w, r, clean.String(), http.StatusTemporaryRedirect)
				return
			}
		}
	}

	if normalizePhpMyAdminUpstreamPath(r.URL.Path, routePrefix) == "/js/dist/"+phpMyAdminValidatorShim {
		servePhpMyAdminValidatorShim(w)
		return
	}

	h.TouchInstance(environmentName, time.Now().UTC())

	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(inst.Host, strconv.Itoa(int(inst.Port))),
		Path:   "/",
	}

	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host

			req.URL.Path = normalizePhpMyAdminUpstreamPath(req.URL.Path, routePrefix)
			req.URL.RawPath = ""
			req.RequestURI = ""

			query := req.URL.Query()
			if gatewayToken != "" && query.Get("token") == gatewayToken {
				query.Del("token")
			}
			query = sanitizePhpMyAdminQuery(query)
			phpMyAdminToken := phpMyAdminCSRFTokenFromCookie(req)
			if shouldAttachPhpMyAdminToken(req.Method, query) {
				ensurePhpMyAdminTokenParam(query, phpMyAdminToken)
			}
			if req.Method == http.MethodPost {
				ensurePhpMyAdminServerParam(query)
				if err := sanitizePhpMyAdminPostForm(req, phpMyAdminToken); err != nil {
					logger.Warn("failed to sanitize phpMyAdmin POST form", zap.Error(err))
				}
			}
			req.URL.RawQuery = query.Encode()

			console.SetForwardHeaders(req, r.RemoteAddr)
			req.Header.Del("Accept-Encoding")
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			logger := logging.FromRequest(request, h.Logger).With(
				zap.String("environment", environmentName),
			)
			logger.Warn("mysql console proxy error", zap.Error(err))
			console.ErrorResponse(writer, http.StatusBadGateway, "mysql console proxy request failed")
		},
		ModifyResponse: func(response *http.Response) error {
			if location := response.Header.Get("Location"); location != "" {
				response.Header.Set("Location", rewritePhpMyAdminLocation(location, routePrefix))
			}
			response.Header.Del("Content-Security-Policy")
			response.Header.Del("Content-Security-Policy-Report-Only")
			response.Header.Del("X-Frame-Options")

			if shouldRewritePhpMyAdminHTML(response) {
				body, err := readPhpMyAdminResponseBody(response)
				if err != nil {
					return err
				}
				if token := extractPhpMyAdminToken(string(body)); token != "" {
					response.Header.Add("Set-Cookie", phpMyAdminCSRFCookieHeader(routePrefix, token))
				}
				rewritten := []byte(rewritePhpMyAdminHTML(string(body), routePrefix, isPhpMyAdminAjaxRequest(response.Request)))
				response.Body = io.NopCloser(strings.NewReader(string(rewritten)))
				response.ContentLength = int64(len(rewritten))
				response.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
				response.Header.Del("Content-Encoding")
				response.Header.Del("ETag")
				response.Header.Del("Last-Modified")
			} else if shouldRewritePhpMyAdminAjaxJSON(response) {
				body, err := readPhpMyAdminResponseBody(response)
				if err != nil {
					return err
				}
				rewritten, _ := rewritePhpMyAdminAjaxJSON(body, routePrefix)
				response.Body = io.NopCloser(bytes.NewReader(rewritten))
				response.ContentLength = int64(len(rewritten))
				response.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
				response.Header.Del("Content-Encoding")
				response.Header.Del("ETag")
				response.Header.Del("Last-Modified")
			}
			return nil
		},
	}

	proxy.ServeHTTP(w, r)
}

func normalizePhpMyAdminUpstreamPath(requestPath, routePrefix string) string {
	rewritten := strings.TrimPrefix(requestPath, routePrefix)
	rewritten = strings.TrimPrefix(rewritten, "/")
	if rewritten == "" {
		rewritten = "/"
	} else {
		rewritten = path.Clean("/" + rewritten)
	}
	if rewritten == "/js/dist/messages.php" {
		return "/js/messages.php"
	}
	return singleJoiningSlash("/", rewritten)
}

func sanitizePhpMyAdminQuery(query url.Values) url.Values {
	if len(query) == 0 {
		return query
	}
	cleaned := url.Values{}
	for key, values := range query {
		if strings.TrimSpace(key) == "" {
			continue
		}
		for _, value := range values {
			appendPhpMyAdminQueryValue(cleaned, key, value)
		}
	}
	if values := cleaned["token"]; len(values) > 0 {
		filtered := values[:0]
		for _, value := range values {
			if !isInvalidPhpMyAdminToken(value) {
				filtered = append(filtered, value)
			}
		}
		if len(filtered) == 0 {
			cleaned.Del("token")
		} else {
			cleaned["token"] = filtered
		}
	}
	return cleaned
}

func ensurePhpMyAdminServerParam(values url.Values) {
	if isInvalidPhpMyAdminToken(values.Get("server")) {
		values.Set("server", "1")
	}
}

func ensurePhpMyAdminTokenParam(values url.Values, token string) {
	if token == "" {
		return
	}
	if isInvalidPhpMyAdminToken(values.Get("token")) {
		values.Set("token", token)
	}
}

func shouldAttachPhpMyAdminToken(method string, query url.Values) bool {
	if method == http.MethodPost {
		return true
	}
	return query.Get("ajax_request") != "" || query.Get("ajax_page_request") != "" || query.Get("route") != ""
}

func sanitizePhpMyAdminPostForm(req *http.Request, phpMyAdminToken string) error {
	if req == nil || req.Body == nil {
		return nil
	}
	contentType := strings.ToLower(req.Header.Get("Content-Type"))
	if !strings.HasPrefix(strings.TrimSpace(contentType), "application/x-www-form-urlencoded") {
		return nil
	}
	body, err := io.ReadAll(req.Body)
	if err != nil {
		return err
	}
	values, err := url.ParseQuery(string(body))
	if err != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		return err
	}
	ensurePhpMyAdminServerParam(values)
	if isInvalidPhpMyAdminToken(values.Get("token")) {
		if phpMyAdminToken != "" {
			values.Set("token", phpMyAdminToken)
		} else if values.Has("token") {
			values.Del("token")
		}
	}
	encoded := values.Encode()
	req.Body = io.NopCloser(strings.NewReader(encoded))
	req.ContentLength = int64(len(encoded))
	req.Header.Set("Content-Length", strconv.Itoa(len(encoded)))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader(encoded)), nil
	}
	return nil
}

func phpMyAdminCSRFTokenFromCookie(req *http.Request) string {
	if req == nil {
		return ""
	}
	cookie, err := req.Cookie(phpMyAdminCSRFCookie)
	if err != nil {
		return ""
	}
	token := strings.TrimSpace(cookie.Value)
	if isInvalidPhpMyAdminToken(token) {
		return ""
	}
	return token
}

func phpMyAdminCSRFCookieHeader(pathPrefix, token string) string {
	cookie := &http.Cookie{
		Name:     phpMyAdminCSRFCookie,
		Value:    token,
		Path:     strings.TrimRight(pathPrefix, "/") + "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	}
	return cookie.String()
}

var (
	phpMyAdminInputTokenPattern = regexp.MustCompile(`(?is)<input\b[^>]*\bname\s*=\s*["']token["'][^>]*>`)
	phpMyAdminValuePattern      = regexp.MustCompile(`(?is)\bvalue\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	phpMyAdminURLTokenPattern   = regexp.MustCompile(`(?i)[?&]token=([^&#"']+)`)
)

func extractPhpMyAdminToken(html string) string {
	for _, input := range phpMyAdminInputTokenPattern.FindAllString(html, -1) {
		matches := phpMyAdminValuePattern.FindStringSubmatch(input)
		if len(matches) < 3 {
			continue
		}
		token := matches[1]
		if token == "" {
			token = matches[2]
		}
		if token = validExtractedPhpMyAdminToken(token); token != "" {
			return token
		}
	}
	for _, matches := range phpMyAdminURLTokenPattern.FindAllStringSubmatch(html, -1) {
		if len(matches) < 2 {
			continue
		}
		token, err := url.QueryUnescape(strings.ReplaceAll(matches[1], "&amp;", "&"))
		if err != nil {
			continue
		}
		if token = validExtractedPhpMyAdminToken(token); token != "" {
			return token
		}
	}
	return ""
}

func validExtractedPhpMyAdminToken(token string) string {
	token = strings.TrimSpace(token)
	if isInvalidPhpMyAdminToken(token) {
		return ""
	}
	if strings.ContainsAny(token, " \t\r\n") {
		return ""
	}
	return token
}

func appendPhpMyAdminQueryValue(query url.Values, key, value string) {
	if before, after, ok := strings.Cut(value, "undefined"); ok {
		query.Add(key, before)
		appendPhpMyAdminQueryFragment(query, after)
		return
	}
	query.Add(key, value)
}

func appendPhpMyAdminQueryFragment(query url.Values, fragment string) {
	fragment = strings.TrimLeft(fragment, "&?")
	if fragment == "" {
		return
	}
	values, err := url.ParseQuery(fragment)
	if err != nil || len(values) == 0 {
		return
	}
	for key, items := range values {
		for _, value := range items {
			appendPhpMyAdminQueryValue(query, key, value)
		}
	}
}

func isInvalidPhpMyAdminToken(value string) bool {
	switch strings.TrimSpace(value) {
	case "", "undefined", "null":
		return true
	default:
		return false
	}
}

func servePhpMyAdminValidatorShim(w http.ResponseWriter) {
	body := `(function(){try{if(typeof window.extendingValidatorMessages==="function")return;window.extendingValidatorMessages=function(){try{if(window.jQuery&&window.jQuery.validator&&window.jQuery.validator.messages){window.jQuery.extend(window.jQuery.validator.messages,{});}}catch(_){}};}catch(_){}})();`
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, body)
}

func rewritePhpMyAdminLocation(location, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if location == "" || routePrefix == "" {
		return location
	}
	if strings.HasPrefix(location, routePrefix+"/") || location == routePrefix {
		return location
	}
	if strings.HasPrefix(location, "/") && !strings.HasPrefix(location, "//") {
		if location == "/" {
			return routePrefix + "/"
		}
		return routePrefix + "/" + strings.TrimLeft(location, "/")
	}
	return location
}

func shouldRewritePhpMyAdminHTML(response *http.Response) bool {
	if response == nil || response.Body == nil {
		return false
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return false
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	return strings.Contains(contentType, "text/html")
}

func shouldRewritePhpMyAdminAjaxJSON(response *http.Response) bool {
	if response == nil || response.Body == nil || !isPhpMyAdminAjaxRequest(response.Request) {
		return false
	}
	contentType := strings.ToLower(response.Header.Get("Content-Type"))
	return strings.Contains(contentType, "json")
}

func readPhpMyAdminResponseBody(response *http.Response) ([]byte, error) {
	defer response.Body.Close()
	if strings.EqualFold(strings.TrimSpace(response.Header.Get("Content-Encoding")), "gzip") {
		reader, err := gzip.NewReader(response.Body)
		if err != nil {
			return nil, err
		}
		defer func() { _ = reader.Close() }()
		return io.ReadAll(reader)
	}
	return io.ReadAll(response.Body)
}

func rewritePhpMyAdminAjaxJSON(body []byte, routePrefix string) ([]byte, bool) {
	var payload any
	if err := json.Unmarshal(body, &payload); err != nil {
		return body, false
	}
	rewritten, changed := sanitizePhpMyAdminJSONValue(payload, routePrefix)
	if !changed {
		return body, false
	}
	encoded, err := json.Marshal(rewritten)
	if err != nil {
		return body, false
	}
	return encoded, true
}

func sanitizePhpMyAdminJSONValue(value any, routePrefix string) (any, bool) {
	switch typed := value.(type) {
	case []any:
		changed := false
		addedValidatorShim := false
		cleaned := make([]any, 0, len(typed))
		for _, item := range typed {
			if isPhpMyAdminFunctionsScriptJSONItem(item, routePrefix) {
				changed = true
				if !addedValidatorShim {
					cleaned = append(cleaned, phpMyAdminValidatorShimJSONItem(item))
					addedValidatorShim = true
				}
				continue
			}
			rewritten, itemChanged := sanitizePhpMyAdminJSONValue(item, routePrefix)
			changed = changed || itemChanged
			cleaned = append(cleaned, rewritten)
		}
		return cleaned, changed
	case map[string]any:
		changed := false
		cleaned := make(map[string]any, len(typed))
		for key, item := range typed {
			rewritten, itemChanged := sanitizePhpMyAdminJSONValue(item, routePrefix)
			changed = changed || itemChanged
			cleaned[key] = rewritten
		}
		return cleaned, changed
	case string:
		rewritten := rewritePhpMyAdminJSONText(typed, routePrefix)
		return rewritten, rewritten != typed
	default:
		return value, false
	}
}

func rewritePhpMyAdminJSONText(value, routePrefix string) string {
	rewritten := stripPhpMyAdminAjaxBaseScripts(value, routePrefix)
	rewritten = rewritePhpMyAdminURLLiterals(rewritten, routePrefix)
	if normalized, ok := rewritePhpMyAdminURLString(rewritten, routePrefix); ok {
		return normalized
	}
	return rewritten
}

func isPhpMyAdminFunctionsScriptJSONItem(value any, routePrefix string) bool {
	switch typed := value.(type) {
	case string:
		return isPhpMyAdminFunctionsScriptReference(typed, routePrefix)
	case map[string]any:
		for _, item := range typed {
			if text, ok := item.(string); ok && isPhpMyAdminFunctionsScriptReference(text, routePrefix) {
				return true
			}
		}
	}
	return false
}

func phpMyAdminValidatorShimJSONItem(original any) any {
	if _, ok := original.(map[string]any); ok {
		return map[string]any{
			"name": phpMyAdminValidatorShim,
			"fire": false,
		}
	}
	return phpMyAdminValidatorShim
}

func rewritePhpMyAdminHTML(html, routePrefix string, ajaxResponse bool) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" {
		return html
	}
	rewritten := rewritePhpMyAdminURLLiterals(html, routePrefix)
	rewritten = dedupePhpMyAdminScriptTags(rewritten, routePrefix)
	if ajaxResponse {
		rewritten = stripPhpMyAdminAjaxBaseScripts(rewritten, routePrefix)
	}
	return injectPhpMyAdminRuntimeBootstrap(rewritten, routePrefix)
}

func rewritePhpMyAdminURLLiterals(value, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" {
		return value
	}
	replacer := strings.NewReplacer(
		`href="/js/`, `href="`+routePrefix+`/js/`,
		`src="/js/`, `src="`+routePrefix+`/js/`,
		`href="/themes/`, `href="`+routePrefix+`/themes/`,
		`src="/themes/`, `src="`+routePrefix+`/themes/`,
		`href="/libraries/`, `href="`+routePrefix+`/libraries/`,
		`src="/libraries/`, `src="`+routePrefix+`/libraries/`,
		`href="/index.php`, `href="`+routePrefix+`/index.php`,
		`action="/index.php`, `action="`+routePrefix+`/index.php`,
	)
	return replacer.Replace(value)
}

func rewritePhpMyAdminURLString(value, routePrefix string) (string, bool) {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || strings.TrimSpace(value) != value || value == "" {
		return value, false
	}
	parsed, err := url.Parse(strings.ReplaceAll(value, "&amp;", "&"))
	if err != nil || parsed.Path == "" {
		return value, false
	}
	if strings.HasPrefix(parsed.Path, routePrefix+"/") || parsed.Path == routePrefix {
		return value, false
	}
	if !isPhpMyAdminProxyPath(parsed.Path) {
		return value, false
	}
	rewritten := routePrefix + "/" + strings.TrimLeft(parsed.Path, "/")
	if parsed.RawQuery != "" {
		rewritten += "?" + parsed.RawQuery
	}
	if parsed.Fragment != "" {
		rewritten += "#" + parsed.Fragment
	}
	return rewritten, rewritten != value
}

func isPhpMyAdminProxyPath(value string) bool {
	return value == "/" ||
		value == "/index.php" ||
		strings.HasPrefix(value, "/index.php/") ||
		strings.HasPrefix(value, "/js/") ||
		strings.HasPrefix(value, "/themes/") ||
		strings.HasPrefix(value, "/libraries/")
}

var scriptSrcTagPattern = regexp.MustCompile(`(?is)<script\b[^>]*\bsrc\s*=\s*(?:"([^"]+)"|'([^']+)')[^>]*>\s*</script>`)

func isPhpMyAdminAjaxRequest(req *http.Request) bool {
	if req == nil {
		return false
	}
	query := req.URL.Query()
	return query.Get("ajax_request") != "" || query.Get("ajax_page_request") != ""
}

func stripPhpMyAdminAjaxBaseScripts(html, routePrefix string) string {
	return scriptSrcTagPattern.ReplaceAllStringFunc(html, func(tag string) string {
		rawSrc := phpMyAdminScriptTagSrc(tag)
		if rawSrc == "" {
			return tag
		}
		if isPhpMyAdminFunctionsScriptReference(rawSrc, routePrefix) {
			return ""
		}
		return tag
	})
}

func isPhpMyAdminFunctionsScriptReference(value, routePrefix string) bool {
	path := phpMyAdminScriptPath(value, routePrefix)
	if path == "/js/dist/functions.js" || path == "/functions.js" {
		return true
	}
	value = strings.ReplaceAll(strings.TrimSpace(value), "&amp;", "&")
	if strings.Contains(value, "/js/dist/functions.js") || strings.HasPrefix(value, "js/dist/functions.js") {
		return true
	}
	name := value
	if queryStart := strings.Index(name, "?"); queryStart >= 0 {
		name = name[:queryStart]
	}
	return name == "functions.js"
}

func dedupePhpMyAdminScriptTags(html, routePrefix string) string {
	seen := map[string]struct{}{}
	return scriptSrcTagPattern.ReplaceAllStringFunc(html, func(tag string) string {
		rawSrc := phpMyAdminScriptTagSrc(tag)
		key, ok := phpMyAdminScriptDedupeKey(rawSrc, routePrefix)
		if !ok {
			return tag
		}
		if _, exists := seen[key]; exists {
			return ""
		}
		seen[key] = struct{}{}
		return tag
	})
}

func phpMyAdminScriptTagSrc(tag string) string {
	matches := scriptSrcTagPattern.FindStringSubmatch(tag)
	if len(matches) < 3 {
		return ""
	}
	if matches[1] != "" {
		return matches[1]
	}
	return matches[2]
}

func phpMyAdminScriptDedupeKey(rawSrc, routePrefix string) (string, bool) {
	src := strings.ReplaceAll(strings.TrimSpace(rawSrc), "&amp;", "&")
	if src == "" {
		return "", false
	}
	parsed, err := url.Parse(src)
	if err == nil && parsed.Path != "" {
		src = parsed.Path
		if parsed.RawQuery != "" {
			src += "?" + parsed.RawQuery
		}
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix != "" && strings.HasPrefix(src, routePrefix+"/") {
		src = strings.TrimPrefix(src, routePrefix)
	}
	pathOnly := phpMyAdminScriptPath(src, "")
	if !strings.HasPrefix(pathOnly, "/js/dist/") || !strings.HasSuffix(pathOnly, ".js") {
		return "", false
	}
	return src, true
}

func phpMyAdminScriptPath(rawSrc, routePrefix string) string {
	src := strings.ReplaceAll(strings.TrimSpace(rawSrc), "&amp;", "&")
	parsed, err := url.Parse(src)
	if err == nil && parsed.Path != "" {
		src = parsed.Path
	}
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix != "" && strings.HasPrefix(src, routePrefix+"/") {
		src = strings.TrimPrefix(src, routePrefix)
	}
	if queryStart := strings.Index(src, "?"); queryStart >= 0 {
		src = src[:queryStart]
	}
	if src == "" || strings.HasPrefix(src, "/") {
		return src
	}
	return "/" + src
}

func injectPhpMyAdminRuntimeBootstrap(html, routePrefix string) string {
	if strings.Contains(html, `data-admin-gateway-pma-bootstrap`) {
		return html
	}
	script := phpMyAdminRuntimeBootstrapScript(routePrefix)
	lower := strings.ToLower(html)
	headStart := strings.Index(lower, "<head")
	if headStart >= 0 {
		headClose := strings.Index(lower[headStart:], ">")
		if headClose >= 0 {
			insertAt := headStart + headClose + 1
			return html[:insertAt] + script + html[insertAt:]
		}
	}
	return script + html
}

func phpMyAdminRuntimeBootstrapScript(routePrefix string) string {
	prefix := jsStringLiteral(strings.TrimRight(routePrefix, "/") + "/")
	return `<script data-admin-gateway-pma-bootstrap="true">(function(){
var prefix=` + prefix + `;
var current=window.CommonParams;
function ensureValidatorMessages(){try{if(typeof window.extendingValidatorMessages==="function")return;window.extendingValidatorMessages=function(){try{if(window.jQuery&&window.jQuery.validator&&window.jQuery.validator.messages){window.jQuery.extend(window.jQuery.validator.messages,{});}}catch(_){}};}catch(_){}}
function readToken(){try{var input=document.querySelector('input[name="token"]');if(input&&input.value&&input.value!=="undefined")return input.value;var links=document.querySelectorAll('a[href*="token="],form[action*="token="]');for(var i=0;i<links.length;i++){var raw=links[i].getAttribute('href')||links[i].getAttribute('action')||'';var match=raw.match(/[?&]token=([^&#]+)/);if(match&&match[1]&&match[1]!=="undefined")return decodeURIComponent(match[1]);}}catch(_){}return '';}
function normalizeUrl(u){try{if(!u||typeof u!=="string")return u;if(u.indexOf(prefix)===0)return u;var parsed=new URL(u,window.location.origin);if(parsed.origin!==window.location.origin)return u;var p=parsed.pathname;if(p===prefix.slice(0,-1)||p.indexOf(prefix)===0)return parsed.pathname+parsed.search+parsed.hash;if(p==="/"||p==="/index.php"||p.indexOf("/index.php/")===0||p.indexOf("/js/")===0||p.indexOf("/themes/")===0||p.indexOf("/libraries/")===0)return prefix+p.replace(/^\/+/,"")+parsed.search+parsed.hash;}catch(_){}return u;}
function patchHistory(){try{if(window.__adminGatewayPmaHistoryPatched)return;window.__adminGatewayPmaHistoryPatched=true;["pushState","replaceState"].forEach(function(name){var original=history[name];if(typeof original!=="function")return;history[name]=function(state,title,url){if(typeof url==="string")url=normalizeUrl(url);return original.call(this,state,title,url);};});}catch(_){}}
function patchNetwork(){try{if(window.__adminGatewayPmaNetworkPatched)return;window.__adminGatewayPmaNetworkPatched=true;if(window.XMLHttpRequest&&window.XMLHttpRequest.prototype){var open=window.XMLHttpRequest.prototype.open;window.XMLHttpRequest.prototype.open=function(method,url){if(typeof url==="string")arguments[1]=normalizeUrl(url);return open.apply(this,arguments);};}if(typeof window.fetch==="function"){var fetch=window.fetch;window.fetch=function(input,init){try{if(typeof input==="string")input=normalizeUrl(input);else if(input&&typeof input.url==="string"){var normalized=normalizeUrl(input.url);if(normalized!==input.url)input=new Request(normalized,input);}}catch(_){}return fetch.call(this,input,init);};}}catch(_){}}
function patchJQuery(){try{var jq=window.jQuery||window.$;if(!jq||jq.__adminGatewayPmaAjaxPatched)return;if(typeof jq.ajaxPrefilter==="function"){jq.ajaxPrefilter(function(options){try{if(options&&typeof options.url==="string")options.url=normalizeUrl(options.url);}catch(_){}});jq.__adminGatewayPmaAjaxPatched=true;}}catch(_){}}
function setParam(c,k,v){if(v===undefined||v===null||v==="undefined"||v==="null")return;try{if(typeof c.set==="function")c.set(k,v);else if(typeof c.setAll==="function"){var o={};o[k]=v;c.setAll(o);}}catch(_){}}
function getParam(c,k){try{return typeof c.get==="function"?c.get(k):undefined;}catch(_){return undefined;}}
function isValidQueryValue(value){return value!==""&&value!=="undefined"&&value!=="null";}
function appendQueryParam(params,key,value){if(typeof key!=="string"||params==null)return;value=String(value);if(!isValidQueryValue(value))return;var i=value.indexOf("undefined");if(i>=0){if(i>0)appendQueryParam(params,key,value.slice(0,i));appendCommonQueryFragment(params,value.slice(i+9));return;}params.set(key,value);}
function appendCommonQueryFragment(params,raw){if(!params||!raw)return;var text=String(raw).replace(/^&+/,"").replace(/^\\?+/,"");if(text==="")return;try{var parsed=new URLSearchParams(text);parsed.forEach(function(v,k){appendQueryParam(params,k,v);});}catch(_){}}
function mergeQuery(raw,token){try{var params=new URLSearchParams();appendCommonQueryFragment(params,raw);params.set("server","1");if(isValidQueryValue(token))params.set("token",token);var encoded=params.toString();return encoded?encoded+"&":"server=1&";}catch(_){if(isValidQueryValue(token)){return "server=1&token="+encodeURIComponent(token)+"&";}return "server=1&";}}
function ensurePostForms(){try{var forms=document.querySelectorAll('form');for(var i=0;i<forms.length;i++){var f=forms[i];var action=f.getAttribute('action');if(action)f.setAttribute('action',normalizeUrl(action));var method=(f.getAttribute('method')||'').toLowerCase();if(method&&method!=="post")continue;if(!f.querySelector('input[name="server"]')){var server=document.createElement('input');server.type='hidden';server.name='server';server.value='1';f.appendChild(server);}var token=readToken();if(token&&!f.querySelector('input[name="token"]')){var input=document.createElement('input');input.type='hidden';input.name='token';input.value=token;f.appendChild(input);}}}catch(_){}}
function patch(){try{ensureValidatorMessages();patchHistory();patchNetwork();patchJQuery();var c=window.CommonParams;if(c){var sep=getParam(c,"arg_separator");if(sep!=="&")setParam(c,"arg_separator","&");setParam(c,"rootPath",prefix);var server=getParam(c,"server");if(!server||server==="undefined")setParam(c,"server","1");var token=getParam(c,"token");if(!isValidQueryValue(token)){var found=readToken();if(found){token=found;setParam(c,"token",found);}}setParam(c,"common_query",mergeQuery(getParam(c,"common_query"),token));}ensurePostForms();}catch(_){}}
try{Object.defineProperty(window,"CommonParams",{configurable:true,get:function(){return current;},set:function(v){current=v;setTimeout(patch,0);}});}catch(_){}
ensureValidatorMessages();patchHistory();patchNetwork();patch();document.addEventListener("DOMContentLoaded",patch);document.addEventListener("submit",ensurePostForms,true);var n=0,t=setInterval(function(){patch();if(++n>40)clearInterval(t);},125);
})();</script>`
}

func jsStringLiteral(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return `""`
	}
	return string(encoded)
}

func setMySQLSessionCookie(w http.ResponseWriter, pathPrefix, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     mysqlSessionCookie,
		Value:    token,
		Path:     strings.TrimRight(pathPrefix, "/") + "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) ensureInstance(ctx context.Context, envName string) (*console.Instance, error) {
	h.InstanceMu.Lock()
	if current, ok := h.Instances[envName]; ok {
		current.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		if err := h.WaitForReady(ctx, current.Namespace, current.Deployment); err != nil {
			return nil, err
		}
		return current, nil
	}
	h.InstanceMu.Unlock()

	mysqlService, err := h.resolveMysqlService(envName)
	if err != nil {
		return nil, err
	}

	mysqlHost := strings.TrimSpace(mysqlService.Name)
	mysqlNamespace := strings.TrimSpace(mysqlService.Namespace)
	if mysqlHost == "" || mysqlNamespace == "" {
		return nil, errNoMysqlService
	}
	mysqlFQDN := mysqlHost + "." + mysqlNamespace + ".svc.cluster.local"
	mysqlPort := h.cfg.MySQLPort
	if mysqlPort <= 0 {
		mysqlPort = 3306
	}

	secretName, err := h.resolveSecretName(envName, mysqlNamespace)
	if err != nil {
		return nil, err
	}
	credentials, err := h.readCredentials(ctx, envName, h.resolveCredentialsNamespace(mysqlNamespace), secretName)
	if err != nil {
		return nil, errNoCredentials
	}

	spawnNamespace := strings.TrimSpace(h.cfg.PodNamespace)
	if spawnNamespace == "" {
		spawnNamespace = mysqlNamespace
	}
	if spawnNamespace == "" {
		return nil, fmt.Errorf("mysql console namespace is not configured and could not be inferred from mysql service")
	}
	instanceName := phpMyAdminInstanceName(envName)
	created := &console.Instance{
		Environment: envName,
		Namespace:   spawnNamespace,
		Deployment:  instanceName,
		Service:     instanceName,
		Host:        instanceName + "." + spawnNamespace + ".svc.cluster.local",
		Port:        phpMyAdminServicePort,
		LastAccess:  time.Now().UTC(),
	}

	if err := h.ensureResources(ctx, created, mysqlFQDN, mysqlPort, credentials); err != nil {
		return nil, err
	}

	h.InstanceMu.Lock()
	if existing, ok := h.Instances[envName]; ok {
		existing.LastAccess = time.Now().UTC()
		h.InstanceMu.Unlock()
		if err := h.WaitForReady(ctx, existing.Namespace, existing.Deployment); err != nil {
			return nil, err
		}
		return existing, nil
	}
	h.Instances[envName] = created
	h.InstanceMu.Unlock()

	if err := h.WaitForReady(ctx, created.Namespace, created.Deployment); err != nil {
		return nil, err
	}
	return created, nil
}

func (h *Handler) ensureResources(ctx context.Context, inst *console.Instance, mysqlHost string, mysqlPort int32, credentials mysqlCredentials) error {
	resourceCtx, cancel := context.WithTimeout(ctx, h.ReadinessTimeout)
	defer cancel()

	labels := instanceLabels(inst.Environment)
	replicas := int32(1)
	basePath := mysqlConsoleProxyBasePath(inst.Environment)
	absoluteURI := h.phpMyAdminAbsoluteURI(inst.Environment)
	configBase64 := phpMyAdminConfigBase64(absoluteURI, basePath, mysqlHost, mysqlPort, credentials.Username, credentials.Password)
	sessionConfigName := phpMyAdminSessionConfigMapName(inst.Environment)
	blowfishSecret := phpMyAdminBlowfishSecret(inst.Environment, mysqlHost)

	sessionConfig := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: sessionConfigName, Namespace: inst.Namespace, Labels: labels},
		Data: map[string]string{
			phpMyAdminSessionINI: phpMyAdminSessionINIConfig(basePath),
		},
	}
	if _, err := h.K8s.CoreV1().ConfigMaps(inst.Namespace).Create(resourceCtx, sessionConfig, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		existing, getErr := h.K8s.CoreV1().ConfigMaps(inst.Namespace).Get(resourceCtx, sessionConfigName, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		existing.Labels = labels
		existing.Data = sessionConfig.Data
		if _, updateErr := h.K8s.CoreV1().ConfigMaps(inst.Namespace).Update(resourceCtx, existing, metav1.UpdateOptions{}); updateErr != nil {
			return updateErr
		}
	}

	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Deployment, Namespace: inst.Namespace, Labels: labels},
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					InitContainers: []corev1.Container{{
						Name:            "prepare-phpmyadmin-storage",
						Image:           h.cfg.Image,
						ImagePullPolicy: console.ParseImagePullPolicy(h.cfg.ImagePullPolicy),
						Command:         []string{"php", "-r", phpMyAdminConfigStorageInitScript()},
						Env: []corev1.EnvVar{
							{Name: "PMA_HOST", Value: mysqlHost},
							{Name: "PMA_PORT", Value: strconv.Itoa(int(mysqlPort))},
							{Name: "PMA_USER", Value: credentials.StorageUsername},
							{Name: "PMA_PASSWORD", Value: credentials.StoragePassword},
							{Name: "PMA_APP_USER", Value: credentials.Username},
							{Name: "PMA_CONTROL_DATABASE", Value: phpMyAdminPMADB},
						},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("25m"),
								corev1.ResourceMemory: resource.MustParse("64Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("100m"),
								corev1.ResourceMemory: resource.MustParse("128Mi"),
							},
						},
					}},
					Containers: []corev1.Container{{
						Name:            "phpmyadmin",
						Image:           h.cfg.Image,
						ImagePullPolicy: console.ParseImagePullPolicy(h.cfg.ImagePullPolicy),
						Ports: []corev1.ContainerPort{{
							Name: "http", ContainerPort: phpMyAdminTargetPort, Protocol: corev1.ProtocolTCP,
						}},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("50m"),
								corev1.ResourceMemory: resource.MustParse("128Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("200m"),
								corev1.ResourceMemory: resource.MustParse("256Mi"),
							},
						},
						Env: []corev1.EnvVar{
							{Name: "PMA_AUTH_TYPE", Value: "config"},
							{Name: "PMA_HOST", Value: mysqlHost},
							{Name: "PMA_PORT", Value: strconv.Itoa(int(mysqlPort))},
							{Name: "PMA_USER", Value: credentials.Username},
							{Name: "PMA_PASSWORD", Value: credentials.Password},
							{Name: "PMA_ABSOLUTE_URI", Value: absoluteURI},
							{Name: "PMA_CONFIG_BASE64", Value: configBase64},
							{Name: "PMA_USER_CONFIG_BASE64", Value: configBase64},
							{Name: "PMA_BLOWFISH_SECRET", Value: blowfishSecret},
							{Name: "HIDE_PHP_VERSION", Value: "true"},
							{Name: "UPLOAD_LIMIT", Value: "0"},
						},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      "phpmyadmin-session-config",
							MountPath: "/usr/local/etc/php/conf.d/" + phpMyAdminSessionINI,
							SubPath:   phpMyAdminSessionINI,
							ReadOnly:  true,
						}},
						ReadinessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromInt32(phpMyAdminTargetPort)},
							},
							InitialDelaySeconds: 5,
							PeriodSeconds:       5,
							TimeoutSeconds:      2,
							FailureThreshold:    12,
						},
					}},
					Tolerations: []corev1.Toleration{
						{
							Key:      "pool",
							Operator: corev1.TolerationOpExists,
							Effect:   corev1.TaintEffectNoSchedule,
						},
					},
					Volumes: []corev1.Volume{{
						Name: "phpmyadmin-session-config",
						VolumeSource: corev1.VolumeSource{
							ConfigMap: &corev1.ConfigMapVolumeSource{
								LocalObjectReference: corev1.LocalObjectReference{Name: sessionConfigName},
								Items: []corev1.KeyToPath{{
									Key:  phpMyAdminSessionINI,
									Path: phpMyAdminSessionINI,
								}},
							},
						},
					}},
				},
			},
		},
	}

	if _, err := h.K8s.AppsV1().Deployments(inst.Namespace).Create(resourceCtx, deployment, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		existing, getErr := h.K8s.AppsV1().Deployments(inst.Namespace).Get(resourceCtx, inst.Deployment, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		existing.Labels = labels
		existing.Spec = deployment.Spec
		if _, updateErr := h.K8s.AppsV1().Deployments(inst.Namespace).Update(resourceCtx, existing, metav1.UpdateOptions{}); updateErr != nil {
			return updateErr
		}
	}

	service := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: inst.Service, Namespace: inst.Namespace, Labels: labels},
		Spec: corev1.ServiceSpec{
			Type:            corev1.ServiceTypeClusterIP,
			Selector:        labels,
			SessionAffinity: corev1.ServiceAffinityClientIP,
			Ports: []corev1.ServicePort{{
				Name:       "http",
				Port:       phpMyAdminServicePort,
				TargetPort: intstr.FromInt32(phpMyAdminTargetPort),
				Protocol:   corev1.ProtocolTCP,
			}},
		},
	}
	if _, err := h.K8s.CoreV1().Services(inst.Namespace).Create(resourceCtx, service, metav1.CreateOptions{}); err != nil {
		if !apierrors.IsAlreadyExists(err) {
			return err
		}
		existing, getErr := h.K8s.CoreV1().Services(inst.Namespace).Get(resourceCtx, inst.Service, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		existing.Labels = labels
		existing.Spec.Type = service.Spec.Type
		existing.Spec.Selector = service.Spec.Selector
		existing.Spec.SessionAffinity = service.Spec.SessionAffinity
		existing.Spec.Ports = service.Spec.Ports
		if _, updateErr := h.K8s.CoreV1().Services(inst.Namespace).Update(resourceCtx, existing, metav1.UpdateOptions{}); updateErr != nil {
			return updateErr
		}
	}

	h.Logger.Info("ensured mysql console instance", zap.String("environment", inst.Environment), zap.String("deployment", inst.Deployment))
	return nil
}

func mysqlConsoleProxyBasePath(environmentName string) string {
	return "/api/admin/mysql/console/" + url.PathEscape(environmentName) + "/proxy/"
}

func phpMyAdminSessionConfigMapName(environmentName string) string {
	return phpMyAdminInstanceName(environmentName) + "-session"
}

func phpMyAdminSessionINIConfig(cookiePath string) string {
	cookiePath = strings.TrimSpace(cookiePath)
	if cookiePath == "" {
		cookiePath = "/"
	}
	sessionTTLSeconds := 1440
	return fmt.Sprintf(
		"session.gc_maxlifetime = %d\n"+
			"session.cookie_lifetime = %d\n"+
			"session.cookie_path = %q\n"+
			"session.cookie_samesite = \"Lax\"\n",
		sessionTTLSeconds,
		sessionTTLSeconds,
		cookiePath,
	)
}

func (h *Handler) phpMyAdminAbsoluteURI(environmentName string) string {
	basePath := mysqlConsoleProxyBasePath(environmentName)
	host := strings.TrimSpace(h.cfg.GatewayHost)
	if host == "" {
		return basePath
	}
	host = strings.TrimPrefix(host, "https://")
	host = strings.TrimPrefix(host, "http://")
	host = strings.TrimRight(host, "/")
	return "https://" + host + basePath
}

func phpMyAdminConfigBase64(absoluteURI, cookiePath, mysqlHost string, mysqlPort int32, username, password string) string {
	absoluteURI = strings.TrimSpace(absoluteURI)
	if absoluteURI == "" {
		absoluteURI = strings.TrimSpace(cookiePath)
	}
	if absoluteURI == "" {
		absoluteURI = "/"
	}
	cookiePath = strings.TrimSpace(cookiePath)
	if cookiePath == "" {
		cookiePath = "/"
	}
	sessionTTLSeconds := 1440
	blowfishSecret := phpMyAdminBlowfishSecret(absoluteURI, mysqlHost, username, password)
	config := fmt.Sprintf(
		"<?php\n"+
			"$server = 1;\n"+
			"$cfg['blowfish_secret'] = getenv('PMA_BLOWFISH_SECRET') ?: %q;\n"+
			"$cfg['ServerDefault'] = $server;\n"+
			"$cfg['DefaultLang'] = 'en';\n"+
			"$cfg['Lang'] = 'en';\n"+
			"$cfg['Servers'][$server]['host'] = %q;\n"+
			"$cfg['Servers'][$server]['port'] = %q;\n"+
			"$cfg['Servers'][$server]['connect_type'] = 'tcp';\n"+
			"$cfg['Servers'][$server]['extension'] = 'mysqli';\n"+
			"$cfg['Servers'][$server]['auth_type'] = 'config';\n"+
			"$cfg['Servers'][$server]['user'] = %q;\n"+
			"$cfg['Servers'][$server]['password'] = %q;\n"+
			"$cfg['Servers'][$server]['AllowNoPassword'] = false;\n"+
			"$cfg['Servers'][$server]['ssl'] = true;\n"+
			"$cfg['Servers'][$server]['ssl_verify'] = false;\n"+
			phpMyAdminConfigStorageConfig()+
			"$cfg['ForceSSL'] = false;\n"+
			"$cfg['PmaAbsoluteUri'] = %q;\n"+
			"$cfg['LoginCookieValidity'] = %d;\n"+
			"$cfg['LoginCookieStore'] = 0;\n"+
			"ini_set('session.cookie_lifetime', %d);\n"+
			"ini_set('session.gc_maxlifetime', %d);\n"+
			"ini_set('session.gc_probability', 1);\n"+
			"ini_set('session.gc_divisor', 100);\n"+
			"ini_set('session.cookie_path', %q);\n"+
			"ini_set('session.cookie_samesite', 'Lax');\n",
		blowfishSecret,
		mysqlHost,
		strconv.Itoa(int(mysqlPort)),
		username,
		password,
		absoluteURI,
		sessionTTLSeconds,
		sessionTTLSeconds,
		sessionTTLSeconds,
		cookiePath,
	)
	return base64.StdEncoding.EncodeToString([]byte(config))
}

func phpMyAdminConfigStorageConfig() string {
	return fmt.Sprintf(
		"$cfg['Servers'][$server]['pmadb'] = %q;\n"+
			"$cfg['Servers'][$server]['bookmarktable'] = 'pma__bookmark';\n"+
			"$cfg['Servers'][$server]['relation'] = 'pma__relation';\n"+
			"$cfg['Servers'][$server]['table_info'] = 'pma__table_info';\n"+
			"$cfg['Servers'][$server]['table_coords'] = 'pma__table_coords';\n"+
			"$cfg['Servers'][$server]['pdf_pages'] = 'pma__pdf_pages';\n"+
			"$cfg['Servers'][$server]['column_info'] = 'pma__column_info';\n"+
			"$cfg['Servers'][$server]['history'] = 'pma__history';\n"+
			"$cfg['Servers'][$server]['table_uiprefs'] = 'pma__table_uiprefs';\n"+
			"$cfg['Servers'][$server]['tracking'] = 'pma__tracking';\n"+
			"$cfg['Servers'][$server]['userconfig'] = 'pma__userconfig';\n"+
			"$cfg['Servers'][$server]['users'] = 'pma__users';\n"+
			"$cfg['Servers'][$server]['usergroups'] = 'pma__usergroups';\n"+
			"$cfg['Servers'][$server]['navigationhiding'] = 'pma__navigationhiding';\n"+
			"$cfg['Servers'][$server]['savedsearches'] = 'pma__savedsearches';\n"+
			"$cfg['Servers'][$server]['central_columns'] = 'pma__central_columns';\n"+
			"$cfg['Servers'][$server]['designer_settings'] = 'pma__designer_settings';\n"+
			"$cfg['Servers'][$server]['export_templates'] = 'pma__export_templates';\n",
		phpMyAdminPMADB,
	)
}

func phpMyAdminConfigStorageInitScript() string {
	return `
function skip_config_storage($message) {
    fwrite(STDERR, $message . "\n");
    fwrite(STDERR, "continuing without phpMyAdmin config storage\n");
    exit(0);
}
$host = getenv('PMA_HOST') ?: 'mysql';
$port = (int)(getenv('PMA_PORT') ?: 3306);
$user = getenv('PMA_USER') ?: '';
$password = getenv('PMA_PASSWORD') ?: '';
$appUser = getenv('PMA_APP_USER') ?: $user;
$database = getenv('PMA_CONTROL_DATABASE') ?: 'phpmyadmin';
$sqlPaths = array(
    '/usr/share/phpmyadmin/sql/create_tables.sql',
    '/var/www/html/sql/create_tables.sql',
);
$sqlPath = '';
foreach ($sqlPaths as $candidate) {
    if (is_readable($candidate)) {
        $sqlPath = $candidate;
        break;
    }
}
if ($sqlPath === '') {
    skip_config_storage("phpMyAdmin create_tables.sql not found");
}
$mysqli = null;
for ($attempt = 1; $attempt <= 30; $attempt++) {
    mysqli_report(MYSQLI_REPORT_OFF);
    $mysqli = @new mysqli($host, $user, $password, '', $port);
    if (!$mysqli->connect_errno) {
        break;
    }
    fwrite(STDERR, "waiting for MySQL config storage setup: " . $mysqli->connect_error . "\n");
    sleep(2);
}
if (!$mysqli || $mysqli->connect_errno) {
    skip_config_storage("failed to connect to MySQL for phpMyAdmin config storage");
}
$quote = chr(96);
$quotedDatabase = $quote . str_replace($quote, $quote . $quote, $database) . $quote;
if (!$mysqli->query("CREATE DATABASE IF NOT EXISTS " . $quotedDatabase . " DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")) {
    skip_config_storage("failed to create phpMyAdmin config database: " . $mysqli->error);
}
if (!$mysqli->select_db($database)) {
    skip_config_storage("failed to select phpMyAdmin config database: " . $mysqli->error);
}
$escapedAppUser = $mysqli->real_escape_string($appUser);
$escapedCurrentUser = $mysqli->real_escape_string($user);
if ($escapedAppUser !== '' && $escapedAppUser !== $escapedCurrentUser) {
    if (!$mysqli->query("GRANT SELECT, INSERT, UPDATE, DELETE ON " . $quotedDatabase . ".* TO '" . $escapedAppUser . "'@'%'")) {
        skip_config_storage("failed to grant phpMyAdmin config storage privileges: " . $mysqli->error);
    }
}
$sql = file_get_contents($sqlPath);
if ($sql === false || trim($sql) === '') {
    skip_config_storage("phpMyAdmin create_tables.sql is empty or unreadable");
}
if (!$mysqli->multi_query($sql)) {
    skip_config_storage("failed to import phpMyAdmin config tables: " . $mysqli->error);
}
do {
    if ($result = $mysqli->store_result()) {
        $result->free();
    }
    if ($mysqli->more_results() && !$mysqli->next_result()) {
        skip_config_storage("failed while importing phpMyAdmin config tables: " . $mysqli->error);
    }
} while ($mysqli->more_results());
echo "phpMyAdmin config storage is ready\n";
`
}

func phpMyAdminBlowfishSecret(parts ...string) string {
	hash := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(hash[:])[:32]
}

func (h *Handler) resolveMysqlService(environmentName string) (environment.Service, error) {
	services := h.listServices(environmentName)
	if len(services) == 0 {
		return environment.Service{}, errNoMysqlService
	}

	matching := make([]environment.Service, 0, len(services))
	for _, service := range services {
		if service.Kind == environment.ServiceKindMySQL {
			matching = append(matching, service)
		}
	}
	if len(matching) == 0 {
		return environment.Service{}, errNoMysqlService
	}
	sort.Slice(matching, func(i, j int) bool {
		if matching[i].Namespace == matching[j].Namespace {
			return matching[i].Name < matching[j].Name
		}
		return matching[i].Namespace < matching[j].Namespace
	})

	return matching[0], nil
}

func (h *Handler) resolveSecretName(environmentName, mysqlNamespace string) (string, error) {
	if name := strings.TrimSpace(h.cfg.SecretName); name != "" {
		return name, nil
	}
	if h.nameTemplate == nil {
		return "", errNoSecretName
	}

	var rendered strings.Builder
	err := h.nameTemplate.Execute(&rendered, map[string]any{
		"Environment": environmentName,
		"Namespace":   mysqlNamespace,
		"Env":         environmentName,
	})
	if err != nil {
		return "", fmt.Errorf("render secret name template: %w", err)
	}

	name := strings.TrimSpace(rendered.String())
	if name == "" {
		return "", errNoSecretName
	}
	return name, nil
}

func (h *Handler) hasCredentialConfig() bool {
	return strings.TrimSpace(h.cfg.SecretName) != "" || h.nameTemplate != nil
}

func (h *Handler) resolveCredentialsNamespace(mysqlNamespace string) string {
	// secret_namespace takes priority: allows reading credentials from a different namespace
	// (e.g. flux-system) than the MySQL workload namespace.
	if sn := strings.TrimSpace(h.cfg.SecretNamespace); sn != "" {
		return sn
	}
	if mysqlNamespace != "" {
		return mysqlNamespace
	}
	return "default"
}

func (h *Handler) readCredentials(ctx context.Context, environmentName, namespace, secretName string) (mysqlCredentials, error) {
	if namespace == "" {
		return mysqlCredentials{}, errNoCredentials
	}

	if h.secretBroker != nil {
		secret, err := h.secretBroker.GetSecret(ctx, secretbroker.SecretRef{
			Tool:        secretbroker.ToolMySQL,
			Environment: environmentName,
			Namespace:   namespace,
			Name:        secretName,
		})
		if err != nil {
			return mysqlCredentials{}, err
		}
		return h.mysqlCredentialsFromData(secret.Data)
	}

	if h.getSecret == nil {
		return mysqlCredentials{}, errNoCredentials
	}
	secret, err := h.getSecret(namespace, secretName)
	if err != nil {
		return mysqlCredentials{}, err
	}
	return h.mysqlCredentialsFromSecret(secret)
}

func (h *Handler) mysqlCredentialsFromSecret(secret *corev1.Secret) (mysqlCredentials, error) {
	if secret == nil {
		return mysqlCredentials{}, errNoCredentials
	}

	user, ok := console.SecretStringValue(secret, h.cfg.SecretUserKey)
	if !ok || strings.TrimSpace(user) == "" {
		if def := strings.TrimSpace(h.cfg.DefaultUsername); def != "" {
			user = def
		} else {
			return mysqlCredentials{}, errNoCredentials
		}
	}
	password, ok := console.SecretStringValue(secret, h.cfg.SecretPasswordKey)
	if !ok || strings.TrimSpace(password) == "" {
		return mysqlCredentials{}, errNoCredentials
	}

	credentials := mysqlCredentials{
		Username:        strings.TrimSpace(user),
		Password:        strings.TrimSpace(password),
		StorageUsername: strings.TrimSpace(user),
		StoragePassword: strings.TrimSpace(password),
	}
	if rootPassword, ok := console.SecretStringValue(secret, mysqlRootPasswordKey); ok && strings.TrimSpace(rootPassword) != "" {
		credentials.StorageUsername = "root"
		credentials.StoragePassword = strings.TrimSpace(rootPassword)
	}
	return credentials, nil
}

func (h *Handler) mysqlCredentialsFromData(data map[string]string) (mysqlCredentials, error) {
	user := strings.TrimSpace(data[h.cfg.SecretUserKey])
	if user == "" {
		if def := strings.TrimSpace(h.cfg.DefaultUsername); def != "" {
			user = def
		} else {
			return mysqlCredentials{}, errNoCredentials
		}
	}
	password := strings.TrimSpace(data[h.cfg.SecretPasswordKey])
	if password == "" {
		return mysqlCredentials{}, errNoCredentials
	}

	credentials := mysqlCredentials{
		Username:        user,
		Password:        password,
		StorageUsername: user,
		StoragePassword: password,
	}
	if rootPassword := strings.TrimSpace(data[mysqlRootPasswordKey]); rootPassword != "" {
		credentials.StorageUsername = "root"
		credentials.StoragePassword = rootPassword
	}
	return credentials, nil
}

func (h *Handler) storeSession(ctx context.Context, token string, s session) error {
	payload, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return h.SessionStore.Set(ctx, console.SessionKey(mysqlSessionPrefix, token), payload, time.Until(s.ExpiresAt))
}

func (h *Handler) getSession(token string) (session, bool) {
	payload, err := h.SessionStore.Get(context.Background(), console.SessionKey(mysqlSessionPrefix, token))
	if errors.Is(err, sessionstore.ErrNotFound) {
		return session{}, false
	}
	if err != nil {
		h.Logger.Warn("failed to read mysql console session", zap.Error(err))
		return session{}, false
	}

	var stored session
	if err := json.Unmarshal(payload, &stored); err != nil {
		h.Logger.Warn("failed to decode mysql console session", zap.Error(err))
		_ = h.SessionStore.Delete(context.Background(), console.SessionKey(mysqlSessionPrefix, token))
		return session{}, false
	}
	if time.Now().After(stored.ExpiresAt) {
		_ = h.SessionStore.Delete(context.Background(), console.SessionKey(mysqlSessionPrefix, token))
		return session{}, false
	}
	return stored, true
}

func (h *Handler) touchSession(token string) {
	value, ok := h.getSession(token)
	if !ok {
		return
	}
	value.LastAccess = time.Now().UTC()
	value.ExpiresAt = value.LastAccess.Add(h.SessionTTL)
	if err := h.storeSession(context.Background(), token, value); err != nil {
		h.Logger.Warn("failed to refresh mysql console session", zap.Error(err))
	}
}

func (h *Handler) cleanupInactive(ctx context.Context) {
	now := time.Now().UTC()
	h.InstanceMu.Lock()
	defer h.InstanceMu.Unlock()

	for env, inst := range h.Instances {
		if inst == nil {
			delete(h.Instances, env)
			continue
		}
		if now.Sub(inst.LastAccess) < h.IdleTimeout || h.HasActiveSession(env, mysqlSessionPrefix, now) {
			continue
		}
		cleanupCtx, cancel := context.WithTimeout(ctx, h.TerminationTimeout)
		if err := h.DeleteInstance(cleanupCtx, inst.Namespace, inst.Deployment, inst.Service); err != nil {
			cancel()
			h.Logger.Warn("failed to cleanup mysql console instance", zap.String("environment", env), zap.Error(err))
			continue
		}
		if err := h.K8s.CoreV1().ConfigMaps(inst.Namespace).Delete(cleanupCtx, phpMyAdminSessionConfigMapName(env), metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			h.Logger.Warn("failed to cleanup mysql console session config", zap.String("environment", env), zap.Error(err))
		}
		cancel()
		delete(h.Instances, env)
		h.Logger.Info("cleaned up idle mysql console instance", zap.String("environment", env))
	}

	h.CleanupExpiredSessions(mysqlSessionPrefix, now)
}

var (
	errNoMysqlService = fmt.Errorf("no mysql service")
	errNoSecretName   = fmt.Errorf("mysql credentials secret name is not configured")
	errNoCredentials  = fmt.Errorf("mysql credentials not found in secret")
)

const mysqlSessionPrefix = "mysql:"

func nonNilSessionStore(store sessionstore.Store) sessionstore.Store {
	if store != nil {
		return store
	}
	return sessionstore.NewMemoryStore()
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

func phpMyAdminInstanceName(envName string) string {
	return "admin-gateway-phpmyadmin-" + console.SanitizeDNSLabel(envName)
}

func instanceLabels(envName string) map[string]string {
	safe := console.SanitizeDNSLabel(envName)
	return map[string]string{
		"app.kubernetes.io/name":       "admin-gateway-phpmyadmin",
		"app.kubernetes.io/instance":   safe,
		"app.kubernetes.io/part-of":    "admin-gateway",
		"admin-gateway.io/environment": safe,
		"admin-gateway.io/component":   "mysql-console",
	}
}
