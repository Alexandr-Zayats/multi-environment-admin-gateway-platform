// Package rabbitmqconsole proxies requests to the built-in RabbitMQ Management UI on port 15672.
// Unlike the other consoles, RabbitMQ is not moved to spawned mode: the
// Management UI is part of the broker and cannot be run separately.
package rabbitmqconsole

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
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
	corev1 "k8s.io/api/core/v1"
)

const (
	rabbitmqManagementPort      int32  = 15672
	rabbitmqSessionCookie       string = "rmq_token"
	rabbitmqSessionScriptCookie string = "rmq_token_js"
)

type getSecretFunc func(namespace, name string) (*corev1.Secret, error)
type listServicesFunc func(environment string) []environment.Service

type session struct {
	Environment string    `json:"environment"`
	Host        string    `json:"host"`
	Port        int32     `json:"port"`
	Username    string    `json:"username"`
	Password    string    `json:"password"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

type Handler struct {
	console.ProxiedBase
	cfg          config.RabbitMQConsoleConfig
	listServices listServicesFunc
	transport    http.RoundTripper
}

type LaunchResponse struct {
	URL         string `json:"url"`
	Environment string `json:"environment"`
	Server      string `json:"server"`
	ExpiresAt   string `json:"expiresAt"`
}

type Config struct {
	ConsoleConfig config.RabbitMQConsoleConfig
	ListServices  listServicesFunc
	GetSecret     getSecretFunc
	SecretBroker  *secretbroker.Broker
	SessionStore  sessionstore.Store
	PodNamespace  string
	Logger        *zap.Logger
	Transport     http.RoundTripper
}

var (
	rabbitMQBootstrapScriptSrcRe = regexp.MustCompile(`(?i)(\bsrc\s*=\s*)(["'])([^"']*js/oidc-oauth/bootstrap\.js)(["'])`)
	rabbitMQMainScriptSrcRe      = regexp.MustCompile(`(?i)(<script\b[^>]*\bsrc\s*=\s*["'][^"']*js/main\.js[^"']*["'][^>]*>)`)
	rabbitMQAPIResourceRe        = regexp.MustCompile(`(?i)^[a-z0-9_-]+$`)
)

func New(cfg Config) (*Handler, error) {
	consoleConfig := cfg.ConsoleConfig
	if strings.TrimSpace(consoleConfig.DefaultUsername) == "" {
		consoleConfig.DefaultUsername = "user"
	}
	if strings.TrimSpace(consoleConfig.SecretPasswordKey) == "" {
		consoleConfig.SecretPasswordKey = "rabbitmq-password"
	}

	sessionTTL := 10 * time.Minute
	if consoleConfig.SessionTTL != "" {
		parsed, err := time.ParseDuration(consoleConfig.SessionTTL)
		if err != nil {
			return nil, fmt.Errorf("invalid rabbitmq_console.session_ttl: %w", err)
		}
		if parsed <= 0 {
			return nil, fmt.Errorf("rabbitmq_console.session_ttl must be positive")
		}
		sessionTTL = parsed
	}

	logger := cfg.Logger
	if logger == nil {
		logger = zap.NewNop()
	}

	var parsedTemplate *template.Template
	if consoleConfig.SecretNameTemplate != "" {
		tmpl, err := template.New("rabbitmq_secret_name").Parse(consoleConfig.SecretNameTemplate)
		if err != nil {
			return nil, fmt.Errorf("invalid rabbitmq_console.secret_name_template: %w", err)
		}
		parsedTemplate = tmpl
	}

	return &Handler{
		cfg:          consoleConfig,
		listServices: cfg.ListServices,
		ProxiedBase: console.ProxiedBase{
			Logger:       logger,
			SessionStore: nonNilSessionStore(cfg.SessionStore),
			SessionTTL:   sessionTTL,
			Namespace:    cfg.PodNamespace,
			NameTemplate: parsedTemplate,
			SecretBroker: cfg.SecretBroker,
			GetSecretFn:  cfg.GetSecret,
		},
		transport: nonNilTransport(cfg.Transport),
	}, nil
}

// CreateLaunchHandler resolves RabbitMQ credentials and creates a session token.
// The returned URL embeds the token so subsequent proxy calls are authenticated.
func (h *Handler) CreateLaunchHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		http.Error(w, `{"error":"rabbitmq console is disabled"}`, http.StatusServiceUnavailable)
		return
	}

	if h.listServices == nil {
		http.Error(w, `{"error":"rabbitmq console is unavailable"}`, http.StatusServiceUnavailable)
		return
	}

	environmentName = strings.TrimSpace(environmentName)
	if environmentName == "" {
		http.Error(w, `{"error":"environment is required"}`, http.StatusBadRequest)
		return
	}

	svc, err := h.resolveRabbitMQService(environmentName)
	if err != nil {
		http.Error(w, `{"error":"no rabbitmq service found for environment"}`, http.StatusNotFound)
		return
	}

	svcNamespace := svc.Namespace
	if svcNamespace == "" {
		svcNamespace = environmentName
	}

	// Prefer the management port advertised on the service; fall back to 15672.
	mgmtPort := rabbitmqManagementPort
	for _, p := range svc.Ports {
		if p.Port == 15672 || strings.Contains(strings.ToLower(p.Name), "management") || strings.Contains(strings.ToLower(p.Name), "mgmt") {
			mgmtPort = p.Port
			break
		}
	}

	svcHost := fmt.Sprintf("%s.%s.svc.cluster.local", svc.Name, svcNamespace)

	secretName, err := h.ResolveSecretName(h.cfg.SecretName, environmentName, svcNamespace)
	if err != nil {
		statusCode := http.StatusNotFound
		statusErr := err
		if strings.Contains(err.Error(), "secret name is not configured") {
			statusCode = http.StatusFailedDependency
			statusErr = errNoSecretName
		}
		http.Error(w, `{"error":"`+statusErr.Error()+`"}`, statusCode)
		return
	}

	secretNamespace := h.resolveCredentialsNamespace(svcNamespace)
	username, password, err := h.readCredentials(r.Context(), environmentName, secretNamespace, secretName)
	if err != nil {
		logger.Warn("failed to read rabbitmq credentials",
			zap.Error(err),
			zap.String("environment", environmentName),
		)
		http.Error(w, `{"error":"rabbitmq credentials not available"}`, http.StatusFailedDependency)
		return
	}

	token, err := console.NewToken()
	if err != nil {
		http.Error(w, `{"error":"failed to create rabbitmq console session"}`, http.StatusInternalServerError)
		return
	}

	s := session{
		Environment: environmentName,
		Host:        svcHost,
		Port:        mgmtPort,
		Username:    username,
		Password:    password,
		ExpiresAt:   time.Now().Add(h.SessionTTL),
	}
	if err := h.StoreSession(r.Context(), sessionPrefix, token, s, time.Until(s.ExpiresAt)); err != nil {
		logger.Warn("failed to store rabbitmq console session", zap.Error(err), zap.String("environment", environmentName))
		http.Error(w, `{"error":"failed to create rabbitmq console session"}`, http.StatusInternalServerError)
		return
	}

	response := LaunchResponse{
		URL:         "/rabbitmq/" + url.PathEscape(environmentName) + "/?token=" + url.QueryEscape(token),
		Environment: environmentName,
		Server:      svcHost,
		ExpiresAt:   s.ExpiresAt.UTC().Format(time.RFC3339),
	}

	logger.Info("created rabbitmq console launch session",
		zap.String("environment", environmentName),
		zap.String("host", svcHost),
		zap.Int32("port", mgmtPort),
		zap.String("secret", secretName),
	)

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	if err := json.NewEncoder(w).Encode(response); err != nil {
		http.Error(w, `{"error":"failed to encode response"}`, http.StatusInternalServerError)
	}
}

// ProxyHandler validates the session token and proxies the request to the
// RabbitMQ management UI, injecting an Authorization: Basic header so the
// user never sees the management UI login form.
func (h *Handler) ProxyHandler(w http.ResponseWriter, r *http.Request, environmentName string) {
	logger := logging.FromRequest(r, h.Logger)
	if !h.cfg.Enabled {
		http.Error(w, `{"error":"rabbitmq console is disabled"}`, http.StatusServiceUnavailable)
		return
	}

	// Accept the session token from the query param (initial launch) or from
	// the session cookie set on that first request (all subsequent SPA calls).
	tokenFromQuery := strings.TrimSpace(r.URL.Query().Get("token"))
	sessionToken := tokenFromQuery
	if sessionToken == "" {
		if cookie, err := r.Cookie(rabbitmqSessionCookie); err == nil {
			sessionToken = strings.TrimSpace(cookie.Value)
		}
	}
	if sessionToken == "" {
		sessionToken = strings.TrimSpace(r.Header.Get("X-RabbitMQ-Token"))
	}
	if sessionToken == "" {
		http.Error(w, `{"error":"token is required"}`, http.StatusBadRequest)
		return
	}

	var s session
	ok := h.GetSession(sessionPrefix, sessionToken, &s)
	if !ok {
		http.Error(w, `{"error":"invalid or expired token"}`, http.StatusUnauthorized)
		return
	}
	if s.Environment != environmentName {
		http.Error(w, `{"error":"token environment mismatch"}`, http.StatusForbidden)
		return
	}

	routePrefix := "/rabbitmq/" + url.PathEscape(environmentName)
	if isDoublePrefixedRabbitMQStaticPath(r.URL.Path, routePrefix) {
		http.NotFound(w, r)
		return
	}
	if isRabbitMQOAuthBootstrapPath(r.URL.Path, routePrefix) {
		serveRabbitMQOAuthBootstrapStub(w)
		return
	}
	if isRabbitMQOAuthFallbackPath(r.URL.Path, routePrefix) {
		serveRabbitMQOAuthFallbackStub(w)
		return
	}
	if isRabbitMQGatewayPrefixPath(r.URL.Path, routePrefix) {
		serveRabbitMQGatewayPrefixScript(w, routePrefix)
		return
	}
	if isRabbitMQAuthBootstrapPath(r.URL.Path, routePrefix) {
		serveRabbitMQAuthBootstrapScript(w, routePrefix, s.Username, s.Password)
		return
	}
	if canonicalPath := canonicalRabbitMQRoutePath(r.URL.Path, routePrefix); canonicalPath != "" && canonicalPath != r.URL.Path {
		redirectURL := *r.URL
		redirectURL.Path = canonicalPath
		redirectURL.RawPath = ""
		http.Redirect(w, r, redirectURL.String(), http.StatusFound)
		return
	}
	if tokenFromQuery != "" {
		setRabbitMQSessionCookie(w, tokenFromQuery, routePrefix, s.ExpiresAt)
		http.Redirect(w, r, routePrefix+"/", http.StatusFound)
		return
	}
	if path.Clean("/"+strings.TrimLeft(r.URL.Path, "/")) == routePrefix && !strings.HasSuffix(r.URL.Path, "/") {
		http.Redirect(w, r, routePrefix+"/", http.StatusFound)
		return
	}

	target := &url.URL{
		Scheme: "http",
		Host:   net.JoinHostPort(s.Host, strconv.Itoa(int(s.Port))),
		Path:   "/",
	}

	proxy := &httputil.ReverseProxy{
		Transport: h.transport,
		Director: func(req *http.Request) {
			req.URL.Scheme = target.Scheme
			req.URL.Host = target.Host
			req.Host = target.Host

			// RabbitMQ in these namespaces is configured with
			// management.path_prefix matching the gateway route prefix. Forward
			// requests with that prefix intact so the upstream does not redirect
			// "/" back to the same external URL forever.
			reqPath := req.URL.Path
			if reqPath == "" {
				reqPath = "/"
			}
			req.URL.Path, req.URL.RawPath = normalizeRabbitMQUpstreamURLPath(reqPath, routePrefix)

			// Strip the token query param — it must not be forwarded to RabbitMQ.
			if req.URL.RawQuery != "" {
				q := req.URL.Query()
				q.Del("token")
				req.URL.RawQuery = q.Encode()
			}

			req.RequestURI = ""

			// Inject Basic Auth so the management UI skips its own login form.
			req.SetBasicAuth(s.Username, s.Password)
			logger.Info("rabbitmq credentials injected",
				zap.String("environment", environmentName),
				zap.String("path", req.URL.Path),
			)

			// Force plain upstream responses so ModifyResponse can rewrite the
			// RabbitMQ root HTML before the browser caches ES module URLs.
			req.Header.Set("Accept-Encoding", "identity")
			if isRabbitMQRootPath(reqPath, routePrefix) {
				req.Header.Del("If-None-Match")
				req.Header.Del("If-Modified-Since")
			}

			console.SetForwardHeaders(req, r.RemoteAddr)
			req.Header.Set("X-Forwarded-Prefix", routePrefix)
			req.Header.Set("X-Script-Name", routePrefix)
		},
		ModifyResponse: func(resp *http.Response) error {
			if location := resp.Header.Get("Location"); location != "" {
				resp.Header.Set("Location", rewriteRabbitMQLocation(location, routePrefix, target.Host))
			}

			if shouldServeRabbitMQOAuthBootstrapFallback(resp, routePrefix) {
				_ = resp.Body.Close()
				body := rabbitMQOAuthBootstrapStubBody()
				resp.StatusCode = http.StatusOK
				resp.Status = "200 OK"
				resp.Body = io.NopCloser(bytes.NewReader(body))
				resp.ContentLength = int64(len(body))
				resp.Header.Set("Content-Type", "text/javascript; charset=utf-8")
				resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
				resp.Header.Del("Content-Encoding")
				return nil
			}

			if shouldRewriteRabbitMQHTML(resp) {
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					return err
				}
				_ = resp.Body.Close()
				rewritten := []byte(rewriteRabbitMQHTML(string(body), routePrefix))
				resp.Body = io.NopCloser(strings.NewReader(string(rewritten)))
				resp.ContentLength = int64(len(rewritten))
				resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
				resp.Header.Del("Content-Encoding")
				resp.Header.Del("ETag")
				resp.Header.Del("Last-Modified")
				resp.Header.Set("Cache-Control", "no-store")
			}
			if shouldRewriteRabbitMQJavaScript(resp) {
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					return err
				}
				_ = resp.Body.Close()
				rewritten := []byte(rewriteRabbitMQJavaScript(string(body), routePrefix))
				resp.Body = io.NopCloser(bytes.NewReader(rewritten))
				resp.ContentLength = int64(len(rewritten))
				resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
				resp.Header.Del("Content-Encoding")
				resp.Header.Del("ETag")
				resp.Header.Del("Last-Modified")
				resp.Header.Set("Cache-Control", "no-store")
			}

			return nil
		},
		ErrorHandler: func(writer http.ResponseWriter, request *http.Request, err error) {
			requestLogger := logging.FromRequest(request, h.Logger).With(
				zap.String("environment", environmentName),
			)
			requestLogger.Warn("rabbitmq console proxy error", zap.Error(err))
			http.Error(writer, `{"error":"rabbitmq console proxy request failed"}`, http.StatusBadGateway)
		},
	}

	logger.Debug("proxying rabbitmq management request",
		zap.String("environment", environmentName),
		zap.String("path", r.URL.Path),
	)
	proxy.ServeHTTP(w, r)
}

func (h *Handler) resolveRabbitMQService(environmentName string) (environment.Service, error) {
	if h.listServices == nil {
		return environment.Service{}, errNoRabbitMQService
	}
	services := h.listServices(environmentName)
	if len(services) == 0 {
		return environment.Service{}, errNoRabbitMQService
	}

	matching := make([]environment.Service, 0, len(services))
	for _, svc := range services {
		if svc.Kind == environment.ServiceKindRabbitMQ {
			matching = append(matching, svc)
		}
	}
	if len(matching) == 0 {
		return environment.Service{}, errNoRabbitMQService
	}

	sort.Slice(matching, func(i, j int) bool {
		if matching[i].Namespace == matching[j].Namespace {
			return matching[i].Name < matching[j].Name
		}
		return matching[i].Namespace < matching[j].Namespace
	})
	return matching[0], nil
}

func (h *Handler) resolveCredentialsNamespace(svcNamespace string) string {
	// secret_namespace takes priority: allows reading credentials from a
	// different namespace (e.g. flux-system) than the RabbitMQ workload.
	if sn := strings.TrimSpace(h.cfg.SecretNamespace); sn != "" {
		return sn
	}
	if svcNamespace != "" {
		return svcNamespace
	}
	return "default"
}

func (h *Handler) readCredentials(ctx context.Context, environmentName, namespace, secretName string) (string, string, error) {
	if namespace == "" {
		return "", "", errNoCredentials
	}

	if h.SecretBroker != nil {
		credentials, err := h.SecretBroker.GetCredentials(ctx, secretbroker.CredentialsRequest{
			Tool:            secretbroker.ToolRabbitMQ,
			Environment:     environmentName,
			Namespace:       namespace,
			Name:            secretName,
			UsernameKey:     h.cfg.SecretUserKey,
			PasswordKey:     h.cfg.SecretPasswordKey,
			DefaultUsername: h.cfg.DefaultUsername,
		})
		if err != nil {
			return "", "", err
		}
		return credentials.Username, credentials.Password, nil
	}

	if h.GetSecretFn == nil {
		return "", "", errNoCredentials
	}
	secret, err := h.GetSecretFn(namespace, secretName)
	if err != nil {
		return "", "", err
	}

	user, ok := console.SecretStringValue(secret, h.cfg.SecretUserKey)
	if !ok || strings.TrimSpace(user) == "" {
		if def := strings.TrimSpace(h.cfg.DefaultUsername); def != "" {
			user = def
		} else {
			return "", "", errNoCredentials
		}
	}
	password, ok := console.SecretStringValue(secret, h.cfg.SecretPasswordKey)
	if !ok || strings.TrimSpace(password) == "" {
		return "", "", errNoCredentials
	}

	return user, password, nil
}

func (h *Handler) ActiveSessionCount() int {
	return h.ProxiedBase.ActiveSessionCount(sessionPrefix)
}

func ServeOAuthBootstrapStub(w http.ResponseWriter) {
	serveRabbitMQOAuthBootstrapStub(w)
}

func ServeOAuthFallbackStub(w http.ResponseWriter) {
	serveRabbitMQOAuthFallbackStub(w)
}

func ServeGatewayPrefixScript(w http.ResponseWriter, routePrefix string) {
	serveRabbitMQGatewayPrefixScript(w, routePrefix)
}

func ServeAuthBootstrapScript(w http.ResponseWriter, routePrefix, username, password string) {
	serveRabbitMQAuthBootstrapScript(w, routePrefix, username, password)
}

// ---- helpers ----------------------------------------------------------------

func setRabbitMQSessionCookie(w http.ResponseWriter, token, routePrefix string, expiresAt time.Time) {
	cookiePath := strings.TrimRight(routePrefix, "/")
	http.SetCookie(w, &http.Cookie{
		Name:     rabbitmqSessionCookie,
		Value:    token,
		Path:     cookiePath,
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     rabbitmqSessionScriptCookie,
		Value:    token,
		Path:     cookiePath,
		Expires:  expiresAt,
		HttpOnly: false,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
}

func rabbitMQOAuthBootstrapStubBody() []byte {
	return []byte(`export function oauth_init() { return {enabled: false}; }`)
}

func rabbitMQOAuthFallbackStubBody() []byte {
	return []byte(`window.oauth = window.oauth || {enabled: false};`)
}

func rabbitMQGatewayPrefixScriptBody(routePrefix string) []byte {
	routePrefix = strings.TrimRight(routePrefix, "/")
	body := fmt.Sprintf(`(function () {
  const prefix = %q;
  const tokenCookie = %q;
  const shouldPrefix = (value) => typeof value === 'string' && (value === '/api' || value.startsWith('/api/') || value === '/login' || value.startsWith('/login') || value === '/logout' || value.startsWith('/logout'));
  const normalizeDefaultVhost = (value) => {
    if (typeof value !== 'string') return value;
    const splitAt = value.search(/[?#]/);
    const head = splitAt === -1 ? value : value.slice(0, splitAt);
    const tail = splitAt === -1 ? '' : value.slice(splitAt);
    return head.replace(/^((?:[a-z][a-z0-9+.-]*:)?\/\/[^\/]+)?(\/?api\/(?:queues|exchanges))\/(?:%%2[fF]\/|\/)(.+)$/, function (_, origin, apiPrefix, rest) {
      return (origin || '') + apiPrefix + '/' + rest;
    }) + tail;
  };
  const rewrite = (value) => shouldPrefix(value) ? prefix + normalizeDefaultVhost(value) : value;
  const token = () => {
    const found = document.cookie.split(';').map((part) => part.trim()).find((part) => part.startsWith(tokenCookie + '='));
    return found ? decodeURIComponent(found.slice(tokenCookie.length + 1)) : '';
  };
  const withToken = (init) => {
    const value = token();
    if (!value) return init;
    const next = init ? Object.assign({}, init) : {};
    const headers = new Headers(next.headers || {});
    headers.set('X-RabbitMQ-Token', value);
    next.headers = headers;
    return next;
  };
  const originalFetch = window.fetch;
  if (typeof originalFetch === 'function') {
    window.fetch = function(input, init) {
      if (typeof input === 'string') {
        return originalFetch.call(this, rewrite(input), withToken(init));
      }
      if (input && typeof input.url === 'string') {
        const url = new URL(input.url, window.location.origin);
        if (url.origin === window.location.origin && shouldPrefix(url.pathname)) {
          url.pathname = prefix + normalizeDefaultVhost(url.pathname);
          input = new Request(url.toString(), input);
        }
      }
      return originalFetch.call(this, input, withToken(init));
    };
  }
  const originalOpen = XMLHttpRequest.prototype.open;
  XMLHttpRequest.prototype.open = function(method, url) {
    if (typeof url === 'string') {
      arguments[1] = rewrite(url);
    }
    return originalOpen.apply(this, arguments);
  };
  const originalSend = XMLHttpRequest.prototype.send;
  XMLHttpRequest.prototype.send = function(body) {
    const value = token();
    if (value) {
      try { this.setRequestHeader('X-RabbitMQ-Token', value); } catch (_) {}
    }
    return originalSend.call(this, body);
  };
})();`, routePrefix, rabbitmqSessionScriptCookie)
	return []byte(body)
}

func rabbitMQAuthBootstrapScriptBody(routePrefix, username, password string) []byte {
	routePrefix = strings.TrimRight(routePrefix, "/")
	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	body := fmt.Sprintf(`(function () {
  const prefix = %q;
  const credentials = %q;
  const expires = new Date(Date.now() + 8 * 60 * 60 * 1000);
  const localSet = (key, value) => {
    try { window.localStorage.setItem('rabbitmq.' + key, value); } catch (_) {}
  };
  const hashCode = (value) => {
    let hash = 0;
    if (!value.length) return hash;
    for (let i = 0; i < value.length; i += 1) {
      hash = ((31 * hash) + value.charCodeAt(i)) | 0;
    }
    return hash;
  };
  const shortKey = (key) => {
    const value = (hashCode(key) << 16) >> 16;
    return Math.abs(value).toString(16);
  };
  const parseCookie = () => {
    const found = document.cookie.split(';').map((part) => part.trim()).find((part) => part.startsWith('m='));
    const dict = {};
    if (!found) return dict;
    const raw = found.slice(2);
    if (!raw) return dict;
    raw.split('|').forEach((item) => {
      const index = item.indexOf(':');
      if (index <= 0) return;
      dict[item.slice(0, index)] = unescape(item.slice(index + 1));
    });
    return dict;
  };
  const storeCookie = (cookiePath) => {
    const dict = parseCookie();
    dict[shortKey('loggedIn')] = 'true';
    const encoded = Object.keys(dict).map((key) => key + ':' + escape(dict[key])).join('|');
    document.cookie = 'm=' + encoded + '; expires=' + expires.toUTCString() + '; path=' + cookiePath + '; SameSite=Lax; Secure';
  };
  localSet('credentials', credentials);
  localSet('auth-scheme', 'Basic');
  storeCookie(prefix || '/');
  storeCookie('/');
})();`, routePrefix, auth)
	return []byte(body)
}

func serveRabbitMQOAuthBootstrapStub(w http.ResponseWriter) {
	body := rabbitMQOAuthBootstrapStubBody()
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func serveRabbitMQOAuthFallbackStub(w http.ResponseWriter) {
	body := rabbitMQOAuthFallbackStubBody()
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func serveRabbitMQGatewayPrefixScript(w http.ResponseWriter, routePrefix string) {
	body := rabbitMQGatewayPrefixScriptBody(routePrefix)
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func serveRabbitMQAuthBootstrapScript(w http.ResponseWriter, routePrefix, username, password string) {
	body := rabbitMQAuthBootstrapScriptBody(routePrefix, username, password)
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

func nonNilTransport(transport http.RoundTripper) http.RoundTripper {
	if transport != nil {
		return transport
	}
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	}
}

func normalizeRabbitMQUpstreamPath(requestPath, routePrefix string) string {
	requestPath = path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || routePrefix == "/" {
		return requestPath
	}
	if requestPath == routePrefix {
		return routePrefix + "/"
	}
	return requestPath
}

func normalizeRabbitMQUpstreamURLPath(requestPath, routePrefix string) (string, string) {
	upstreamPath := normalizeRabbitMQUpstreamPath(normalizeRabbitMQAPIPath(requestPath, routePrefix), routePrefix)
	rawPath := ""
	if strings.Contains(upstreamPath, "/%2F") {
		rawPath = upstreamPath
		upstreamPath = strings.Replace(upstreamPath, "%2F", "/", 1)
	}
	return upstreamPath, rawPath
}

func isRabbitMQRootPath(requestPath, routePrefix string) bool {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	return routePrefix != "" && normalizedPath == routePrefix
}

func isRabbitMQOAuthBootstrapPath(requestPath, routePrefix string) bool {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	return normalizedPath == routePrefix+"/js/oidc-oauth/bootstrap.js" || normalizedPath == "/js/oidc-oauth/bootstrap.js"
}

func isRabbitMQOAuthFallbackPath(requestPath, routePrefix string) bool {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	return normalizedPath == routePrefix+"/js/oidc-oauth/oauth-fallback.js" || normalizedPath == "/js/oidc-oauth/oauth-fallback.js"
}

func isRabbitMQGatewayPrefixPath(requestPath, routePrefix string) bool {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	return normalizedPath == routePrefix+"/js/gateway-prefix.js" || normalizedPath == "/js/gateway-prefix.js"
}

func isRabbitMQAuthBootstrapPath(requestPath, routePrefix string) bool {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	return normalizedPath == routePrefix+"/js/gateway-auth.js" || normalizedPath == "/js/gateway-auth.js"
}

func isDoublePrefixedRabbitMQStaticPath(requestPath, routePrefix string) bool {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	legacyProxyPrefix := routePrefix + "/proxy" + routePrefix + "/"
	if !strings.HasPrefix(normalizedPath, legacyProxyPrefix) {
		return false
	}
	suffix := strings.TrimPrefix(normalizedPath, legacyProxyPrefix)
	return strings.HasPrefix(suffix, "js/") ||
		strings.HasPrefix(suffix, "css/") ||
		strings.HasPrefix(suffix, "img/") ||
		strings.HasPrefix(suffix, "assets/") ||
		suffix == "favicon.ico"
}

func canonicalRabbitMQRoutePath(requestPath, routePrefix string) string {
	normalizedPath := path.Clean("/" + strings.TrimLeft(requestPath, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || routePrefix == "/" {
		return ""
	}

	legacyProxyPrefix := routePrefix + "/proxy" + routePrefix
	if normalizedPath == legacyProxyPrefix {
		return routePrefix + "/"
	}
	if strings.HasPrefix(normalizedPath, legacyProxyPrefix+"/") {
		return routePrefix + "/" + strings.TrimPrefix(normalizedPath, legacyProxyPrefix+"/")
	}

	return ""
}

func shouldServeRabbitMQOAuthBootstrapFallback(resp *http.Response, routePrefix string) bool {
	if resp == nil || resp.Request == nil || resp.StatusCode != http.StatusNotFound {
		return false
	}
	requestPath := path.Clean("/" + strings.TrimLeft(resp.Request.URL.Path, "/"))
	routePrefix = strings.TrimRight(routePrefix, "/")
	return requestPath == routePrefix+"/js/oidc-oauth/bootstrap.js" || requestPath == "/js/oidc-oauth/bootstrap.js"
}

func shouldRewriteRabbitMQHTML(resp *http.Response) bool {
	if resp == nil || resp.Body == nil {
		return false
	}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	return strings.Contains(contentType, "text/html")
}

func shouldRewriteRabbitMQJavaScript(resp *http.Response) bool {
	if resp == nil || resp.Body == nil {
		return false
	}
	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(contentType, "javascript") || strings.Contains(contentType, "ecmascript") {
		return true
	}
	if resp.Request == nil || resp.Request.URL == nil {
		return false
	}
	requestPath := strings.ToLower(resp.Request.URL.Path)
	return strings.HasSuffix(requestPath, ".js") || strings.Contains(requestPath, ".js?")
}

func rewriteRabbitMQLocation(location, routePrefix, upstreamHost string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || location == "" {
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

	parsed, err := url.Parse(location)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return location
	}
	if !strings.EqualFold(parsed.Host, upstreamHost) {
		return location
	}
	upstreamPath := parsed.EscapedPath()
	if upstreamPath == "" {
		upstreamPath = "/"
	}
	rewrittenPath := rewriteRabbitMQLocation(upstreamPath, routePrefix, upstreamHost)
	if parsed.RawQuery != "" {
		rewrittenPath += "?" + parsed.RawQuery
	}
	if parsed.Fragment != "" {
		rewrittenPath += "#" + parsed.Fragment
	}
	return rewrittenPath
}

func rewriteRabbitMQHTML(html, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" {
		return html
	}

	replacer := strings.NewReplacer(
		`href="/rabbitmq/`, `href="`+routePrefix+`/`,
		`src="/rabbitmq/`, `src="`+routePrefix+`/`,
		`action="/rabbitmq/`, `action="`+routePrefix+`/`,
		`url('/rabbitmq/`, `url('`+routePrefix+`/`,
		`url("/rabbitmq/`, `url("`+routePrefix+`/`,
		`url(/rabbitmq/`, `url(`+routePrefix+`/`,
		`href="/js/`, `href="`+routePrefix+`/js/`,
		`src="/js/`, `src="`+routePrefix+`/js/`,
		`href="/css/`, `href="`+routePrefix+`/css/`,
		`src="/css/`, `src="`+routePrefix+`/css/`,
		`href="/img/`, `href="`+routePrefix+`/img/`,
		`src="/img/`, `src="`+routePrefix+`/img/`,
		`href="/favicon.ico`, `href="`+routePrefix+`/favicon.ico`,
		`src="/favicon.ico`, `src="`+routePrefix+`/favicon.ico`,
		`action="/login`, `action="`+routePrefix+`/login`,
		`url('/img/`, `url('`+routePrefix+`/img/`,
		`url("/img/`, `url("`+routePrefix+`/img/`,
		`url(/img/`, `url(`+routePrefix+`/img/`,
	)
	rewritten := replacer.Replace(html)
	rewritten = injectRabbitMQGatewayPrefix(rewritten, routePrefix)
	rewritten = injectRabbitMQAuthBootstrap(rewritten, routePrefix)
	rewritten = injectRabbitMQOAuthFallback(rewritten, routePrefix)
	return appendRabbitMQBootstrapCacheBuster(rewritten)
}

func rewriteRabbitMQJavaScript(js, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" {
		return js
	}

	replacer := strings.NewReplacer(
		`"/api/`, `"`+routePrefix+`/api/`,
		`'/api/`, `'`+routePrefix+`/api/`,
		"`/api/", "`"+routePrefix+"/api/",
		`"/api"`, `"`+routePrefix+`/api"`,
		`'/api'`, `'`+routePrefix+`/api'`,
		"`/api`", "`"+routePrefix+"/api`",
		`"/login`, `"`+routePrefix+`/login`,
		`'/login`, `'`+routePrefix+`/login`,
		"`/login", "`"+routePrefix+"/login",
		`"/logout`, `"`+routePrefix+`/logout`,
		`'/logout`, `'`+routePrefix+`/logout`,
		"`/logout", "`"+routePrefix+"/logout",
	)
	return replacer.Replace(js)
}

func normalizeRabbitMQAPIPath(requestPath, routePrefix string) string {
	requestPath = strings.TrimSpace(requestPath)
	if requestPath == "" || routePrefix == "" {
		return requestPath
	}

	apiPrefix := routePrefix + "/api/"
	if !strings.HasPrefix(requestPath, apiPrefix) {
		return requestPath
	}

	remainder := strings.TrimPrefix(requestPath, apiPrefix)
	parts := strings.Split(remainder, "/")
	if len(parts) < 2 {
		return requestPath
	}

	resource := strings.ToLower(strings.TrimSpace(parts[0]))
	if resource == "" || !rabbitMQAPIResourceRe.MatchString(resource) {
		return requestPath
	}

	if isDefaultRabbitMQVHostSegment(parts[1]) {
		return requestPath
	}

	if parts[1] == "" {
		suffix := strings.Join(parts[2:], "/")
		suffix = strings.TrimLeft(suffix, "/")
		if suffix == "" {
			return apiPrefix + resource + "/%2F/"
		}
		return apiPrefix + resource + "/%2F/" + suffix
	}

	if !needsRabbitMQDefaultVHost(resource) {
		return requestPath
	}

	return apiPrefix + resource + "/%2F/" + strings.Join(parts[1:], "/")
}

func isDefaultRabbitMQVHostSegment(segment string) bool {
	return strings.EqualFold(strings.TrimSpace(segment), "%2F")
}

func needsRabbitMQDefaultVHost(resource string) bool {
	switch strings.ToLower(resource) {
	case "queues", "exchanges", "bindings":
		return true
	default:
		return false
	}
}

func injectRabbitMQOAuthFallback(html, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || strings.Contains(html, `/js/oidc-oauth/oauth-fallback.js`) {
		return html
	}

	fallbackSnippet := `<script src="` + routePrefix + `/js/oidc-oauth/oauth-fallback.js"></script>`
	injected := false
	out := rabbitMQMainScriptSrcRe.ReplaceAllStringFunc(html, func(match string) string {
		if injected {
			return match
		}
		injected = true
		return fallbackSnippet + match
	})
	return out
}

func injectRabbitMQGatewayPrefix(html, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || strings.Contains(html, `/js/gateway-prefix.js`) {
		return html
	}

	prefixSnippet := `<script src="` + routePrefix + `/js/gateway-prefix.js"></script>`
	if out, ok := injectRabbitMQHeadScript(html, prefixSnippet); ok {
		return out
	}

	injected := false
	out := rabbitMQMainScriptSrcRe.ReplaceAllStringFunc(html, func(match string) string {
		if injected {
			return match
		}
		injected = true
		return prefixSnippet + match
	})
	return out
}

func injectRabbitMQAuthBootstrap(html, routePrefix string) string {
	routePrefix = strings.TrimRight(routePrefix, "/")
	if routePrefix == "" || strings.Contains(html, `/js/gateway-auth.js`) {
		return html
	}

	authSnippet := `<script src="` + routePrefix + `/js/gateway-auth.js"></script>`
	if out, ok := injectRabbitMQHeadScript(html, authSnippet); ok {
		return out
	}

	injected := false
	out := rabbitMQMainScriptSrcRe.ReplaceAllStringFunc(html, func(match string) string {
		if injected {
			return match
		}
		injected = true
		return authSnippet + match
	})
	return out
}

func injectRabbitMQHeadScript(html, script string) (string, bool) {
	lower := strings.ToLower(html)
	headStart := strings.Index(lower, "<head")
	if headStart >= 0 {
		headClose := strings.Index(lower[headStart:], ">")
		if headClose >= 0 {
			insertAt := headStart + headClose + 1
			return html[:insertAt] + script + html[insertAt:], true
		}
	}
	bodyStart := strings.Index(lower, "<body")
	if bodyStart >= 0 {
		return html[:bodyStart] + script + html[bodyStart:], true
	}
	return html, false
}

func appendRabbitMQBootstrapCacheBuster(html string) string {
	version := strings.TrimSpace(os.Getenv("GATEWAY_RABBITMQ_BOOTSTRAP_ASSET_VERSION"))
	if version == "" {
		version = strings.TrimSpace(os.Getenv("GATEWAY_APP_VERSION"))
	}
	if version == "" {
		version = strings.TrimSpace(os.Getenv("GATEWAY_APP_ENVIRONMENT"))
	}
	if version == "" {
		version = "gateway"
	}
	escapedVersion := url.QueryEscape(version)
	return rabbitMQBootstrapScriptSrcRe.ReplaceAllStringFunc(html, func(match string) string {
		parts := rabbitMQBootstrapScriptSrcRe.FindStringSubmatch(match)
		if len(parts) != 5 || strings.Contains(parts[3], "?") {
			return match
		}
		return parts[1] + parts[2] + parts[3] + "?v=" + escapedVersion + parts[4]
	})
}

func nonNilSessionStore(store sessionstore.Store) sessionstore.Store {
	if store != nil {
		return store
	}
	return sessionstore.NewMemoryStore()
}

const sessionPrefix = "rabbitmq:"

var (
	errNoRabbitMQService = fmt.Errorf("no rabbitmq service found for environment")
	errNoSecretName      = fmt.Errorf("rabbitmq credentials secret name is not configured")
	errNoCredentials     = fmt.Errorf("rabbitmq credentials not found in secret")
)
