package rabbitmqconsole

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/console"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	corev1 "k8s.io/api/core/v1"
)

func TestProxyHandlerPreservesRoutePrefixForPrefixedUpstream(t *testing.T) {
	var upstreamPath string
	var forwardedPrefix string
	var scriptName string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		forwardedPrefix = r.Header.Get("X-Forwarded-Prefix")
		scriptName = r.Header.Get("X-Script-Name")
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/main.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if upstreamPath != "/rabbitmq/dev-cms/js/main.js" {
		t.Fatalf("expected upstream path /rabbitmq/dev-cms/js/main.js, got %q", upstreamPath)
	}
	if forwardedPrefix != "/rabbitmq/dev-cms" {
		t.Fatalf("expected X-Forwarded-Prefix /rabbitmq/dev-cms, got %q", forwardedPrefix)
	}
	if scriptName != "/rabbitmq/dev-cms" {
		t.Fatalf("expected X-Script-Name /rabbitmq/dev-cms, got %q", scriptName)
	}
}

func TestProxyHandlerProxiesNestedRabbitMQAssets(t *testing.T) {
	var upstreamPath string
	var upstreamAuth string
	var upstreamAcceptEncoding string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		upstreamAuth = r.Header.Get("Authorization")
		upstreamAcceptEncoding = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write([]byte(`window.rabbitmqOAuth = { enabled: false };`))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/oidc-oauth/helper.js", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if upstreamPath != "/rabbitmq/dev-cms/js/oidc-oauth/helper.js" {
		t.Fatalf("expected nested asset path to be proxied intact, got %q", upstreamPath)
	}
	if upstreamAuth != "Basic Y21zOnJhYmJpdC1zZWNyZXQ=" {
		t.Fatalf("expected RabbitMQ Basic Auth header, got %q", upstreamAuth)
	}
	if upstreamAcceptEncoding != "identity" {
		t.Fatalf("expected RabbitMQ upstream Accept-Encoding identity, got %q", upstreamAcceptEncoding)
	}
}

func TestProxyHandlerServesOAuthBootstrapStubLocally(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/oidc-oauth/bootstrap.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/javascript") {
		t.Fatalf("expected JavaScript content type, got %q", got)
	}
	if rec.Body.String() != "export function oauth_init() { return {enabled: false}; }" {
		t.Fatalf("expected OAuth disabled stub script, got %s", rec.Body.String())
	}
	if upstreamCalled {
		t.Fatal("expected bootstrap.js stub to be served without proxying upstream")
	}
}

func TestProxyHandlerServesOAuthFallbackStubLocally(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/oidc-oauth/oauth-fallback.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/javascript") {
		t.Fatalf("expected JavaScript content type, got %q", got)
	}
	if rec.Body.String() != "window.oauth = window.oauth || {enabled: false};" {
		t.Fatalf("expected OAuth global fallback script, got %s", rec.Body.String())
	}
	if upstreamCalled {
		t.Fatal("expected oauth fallback script to be served without proxying upstream")
	}
}

func TestProxyHandlerServesGatewayPrefixScriptLocally(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/gateway-prefix.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/javascript") {
		t.Fatalf("expected JavaScript content type, got %q", got)
	}
	body := rec.Body.String()
	for _, expected := range []string{
		`const prefix = "/rabbitmq/dev-cms";`,
		`value === '/api'`,
		`normalizeDefaultVhost`,
		`api\/(?:queues|exchanges)`,
		`XMLHttpRequest.prototype.open`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected gateway prefix script to contain %s, got %s", expected, body)
		}
	}
	if upstreamCalled {
		t.Fatal("expected gateway prefix script to be served without proxying upstream")
	}
}

func TestProxyHandlerServesGatewayAuthScriptLocally(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/gateway-auth.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/javascript") {
		t.Fatalf("expected JavaScript content type, got %q", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected no-store auth script, got %q", got)
	}
	body := rec.Body.String()
	for _, expected := range []string{
		`const prefix = "/rabbitmq/dev-cms";`,
		`const credentials = "Y21zOnJhYmJpdC1zZWNyZXQ=";`,
		`window.localStorage.setItem('rabbitmq.' + key, value)`,
		`localSet('credentials', credentials);`,
		`localSet('auth-scheme', 'Basic');`,
		`dict[shortKey('loggedIn')] = 'true';`,
		`document.cookie = 'm=' + encoded`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected gateway auth script to contain %s, got %s", expected, body)
		}
	}
	if strings.Contains(body, "rabbit-secret") {
		t.Fatalf("expected auth script not to expose plaintext password, got %s", body)
	}
	if upstreamCalled {
		t.Fatal("expected gateway auth script to be served without proxying upstream")
	}
}

func TestProxyHandlerRejectsDoublePrefixedRabbitMQStaticPaths(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/proxy/rabbitmq/dev-cms/js/oidc-oauth/bootstrap.js?v=1", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d: %s", rec.Code, rec.Body.String())
	}
	if upstreamCalled {
		t.Fatal("expected double-prefixed static path to fail locally without proxying upstream")
	}
}

func TestProxyHandlerReturnsBadGatewayWhenRabbitMQUpstreamHangs(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte("late"))
	}))
	t.Cleanup(upstream.Close)

	transport := &http.Transport{ResponseHeaderTimeout: 20 * time.Millisecond}
	handler := newTestHandlerWithTransport(t, upstream.URL, transport)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/oidc-oauth/helper.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	started := time.Now()
	handler.ProxyHandler(rec, req, "dev-cms")
	elapsed := time.Since(started)

	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected status 502, got %d: %s", rec.Code, rec.Body.String())
	}
	if elapsed > time.Second {
		t.Fatalf("expected hung upstream to fail quickly, took %s", elapsed)
	}
}

func TestProxyHandlerServesOAuthBootstrapFallbackWhenUpstreamDoesNotHaveIt(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/oidc-oauth/bootstrap.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); !strings.Contains(got, "text/javascript") {
		t.Fatalf("expected JavaScript content type, got %q", got)
	}
	if body := rec.Body.String(); body != "export function oauth_init() { return {enabled: false}; }" {
		t.Fatalf("expected OAuth disabled fallback script, got %s", body)
	}
}

func TestProxyHandlerInjectsBasicAuthForAPIRequests(t *testing.T) {
	var upstreamAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamAuth = r.Header.Get("Authorization")
		if r.URL.Path != "/rabbitmq/dev-cms/api/overview" {
			t.Fatalf("expected upstream path /rabbitmq/dev-cms/api/overview, got %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"management_version":"test"}`))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/api/overview", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if upstreamAuth != "Basic Y21zOnJhYmJpdC1zZWNyZXQ=" {
		t.Fatalf("expected RabbitMQ Basic Auth header, got %q", upstreamAuth)
	}
}

func TestProxyHandlerRewritesRabbitMQJavaScriptAPIPaths(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write([]byte(`fetch("/api/overview"); fetch('/api/whoami'); window.location="/login"; const logout = '/logout';`))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/js/main.js", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, expected := range []string{
		`fetch("/rabbitmq/dev-cms/api/overview")`,
		`fetch('/rabbitmq/dev-cms/api/whoami')`,
		`window.location="/rabbitmq/dev-cms/login"`,
		`const logout = '/rabbitmq/dev-cms/logout'`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected rewritten JavaScript to contain %s, got %s", expected, body)
		}
	}
}

func TestProxyHandlerRewritesDecodedRabbitMQQueueAndExchangeAPIRoutes(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected string
	}{
		{
			name:     "queue detail route without encoded vhost",
			path:     "/rabbitmq/dev-cms/api/queues/orders",
			expected: "/rabbitmq/dev-cms/api/queues/%2F/orders",
		},
		{
			name:     "exchange detail route without encoded vhost",
			path:     "/rabbitmq/dev-cms/api/exchanges/main-exchange",
			expected: "/rabbitmq/dev-cms/api/exchanges/%2F/main-exchange",
		},
		{
			name:     "queue binding route with doubled slash from upstream decoding",
			path:     "/rabbitmq/dev-cms/api/queues//orders",
			expected: "/rabbitmq/dev-cms/api/queues/%2F/orders",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var upstreamRequestURI string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamRequestURI = r.RequestURI
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			t.Cleanup(upstream.Close)

			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
			rec := httptest.NewRecorder()

			handler := newTestHandler(t, upstream.URL)
			handler.ProxyHandler(rec, req, "dev-cms")

			if rec.Code != http.StatusOK {
				t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
			}
			if upstreamRequestURI != tt.expected {
				t.Fatalf("expected upstream request URI %q, got %q", tt.expected, upstreamRequestURI)
			}
		})
	}
}

func TestProxyHandlerPreservesRabbitMQDefaultVHostWriteActions(t *testing.T) {
	tests := []struct {
		name         string
		method       string
		path         string
		body         string
		expectedURI  string
		expectedBody string
	}{
		{
			name:         "get messages post with encoded default vhost",
			method:       http.MethodPost,
			path:         "/rabbitmq/dev-cms/api/queues/%2F/orders/get",
			body:         `{"count":1,"ackmode":"ack_requeue_true"}`,
			expectedURI:  "/rabbitmq/dev-cms/api/queues/%2F/orders/get",
			expectedBody: `{"count":1,"ackmode":"ack_requeue_true"}`,
		},
		{
			name:         "publish post with decoded default vhost fallback",
			method:       http.MethodPost,
			path:         "/rabbitmq/dev-cms/api/exchanges//amq.default/publish",
			body:         `{"routing_key":"orders","payload":"hello"}`,
			expectedURI:  "/rabbitmq/dev-cms/api/exchanges/%2F/amq.default/publish",
			expectedBody: `{"routing_key":"orders","payload":"hello"}`,
		},
		{
			name:        "purge queue delete with query",
			method:      http.MethodDelete,
			path:        "/rabbitmq/dev-cms/api/queues/%2F/orders/contents?mode=purge",
			expectedURI: "/rabbitmq/dev-cms/api/queues/%2F/orders/contents?mode=purge",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var upstreamMethod string
			var upstreamRequestURI string
			var upstreamBody string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upstreamMethod = r.Method
				upstreamRequestURI = r.RequestURI
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatalf("failed to read upstream body: %v", err)
				}
				upstreamBody = string(body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			t.Cleanup(upstream.Close)

			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
			rec := httptest.NewRecorder()

			handler := newTestHandler(t, upstream.URL)
			handler.ProxyHandler(rec, req, "dev-cms")

			if rec.Code != http.StatusOK {
				t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
			}
			if upstreamMethod != tt.method {
				t.Fatalf("expected upstream method %q, got %q", tt.method, upstreamMethod)
			}
			if upstreamRequestURI != tt.expectedURI {
				t.Fatalf("expected upstream request URI %q, got %q", tt.expectedURI, upstreamRequestURI)
			}
			if upstreamBody != tt.expectedBody {
				t.Fatalf("expected upstream body %q, got %q", tt.expectedBody, upstreamBody)
			}
		})
	}
}

func TestCreateLaunchHandlerRequiresRabbitMQSecretNameOrTemplate(t *testing.T) {
	tests := []struct {
		name               string
		secretName         string
		secretNameTemplate string
	}{
		{
			name:               "secret_name_and_template_empty",
			secretName:         "",
			secretNameTemplate: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := newTestLaunchHandlerWithServices(t, config.RabbitMQConsoleConfig{
				Enabled:            true,
				SecretName:         tt.secretName,
				SecretNameTemplate: tt.secretNameTemplate,
			}, []environment.Service{
				{
					Name:      "rabbitmq",
					Kind:      environment.ServiceKindRabbitMQ,
					Namespace: "dev-cms",
				},
			})

			req := httptest.NewRequest(http.MethodPost, "/api/admin/rabbitmq/console/dev-cms/launch", nil)
			rec := httptest.NewRecorder()

			handler.CreateLaunchHandler(rec, req, "dev-cms")

			if rec.Code != http.StatusFailedDependency {
				t.Fatalf("expected status 424, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestCreateLaunchHandlerReturnsSlashTokenURL(t *testing.T) {
	handler, err := New(Config{
		ConsoleConfig: config.RabbitMQConsoleConfig{
			Enabled:           true,
			SecretName:        "rabbitmq",
			SecretPasswordKey: "rabbitmq-password",
			DefaultUsername:   "cms",
			SessionTTL:        "10m",
		},
		ListServices: func(envName string) []environment.Service {
			return []environment.Service{{
				Name:      "rabbitmq",
				Kind:      environment.ServiceKindRabbitMQ,
				Namespace: envName,
				Ports: []environment.ServicePort{{
					Name:     "http-stats",
					Protocol: "TCP",
					Port:     15672,
				}},
			}}
		},
		GetSecret: func(namespace, name string) (*corev1.Secret, error) {
			if namespace != "dev-cms" || name != "rabbitmq" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &corev1.Secret{Data: map[string][]byte{
				"rabbitmq-password": []byte("rabbit-secret"),
			}}, nil
		},
		SessionStore: sessionstore.NewMemoryStore(),
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/rabbitmq/console/dev-cms/launch", nil)
	rec := httptest.NewRecorder()

	handler.CreateLaunchHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var body LaunchResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(body.URL, "/rabbitmq/dev-cms/?token=") {
		t.Fatalf("expected slash token URL, got %q", body.URL)
	}
}

func TestCreateLaunchHandlerUsesBitnamiRabbitMQSecretDefaults(t *testing.T) {
	handler, err := New(Config{
		ConsoleConfig: config.RabbitMQConsoleConfig{
			Enabled:    true,
			SecretName: "rabbitmq",
			SessionTTL: "10m",
		},
		ListServices: func(envName string) []environment.Service {
			return []environment.Service{{
				Name:      "rabbitmq",
				Kind:      environment.ServiceKindRabbitMQ,
				Namespace: envName,
				Ports: []environment.ServicePort{{
					Name:     "http-stats",
					Protocol: "TCP",
					Port:     15672,
				}},
			}}
		},
		GetSecret: func(namespace, name string) (*corev1.Secret, error) {
			if namespace != "dev-cms" || name != "rabbitmq" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &corev1.Secret{Data: map[string][]byte{
				"rabbitmq-password": []byte("rabbit-secret"),
			}}, nil
		},
		SessionStore: sessionstore.NewMemoryStore(),
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/rabbitmq/console/dev-cms/launch", nil)
	rec := httptest.NewRecorder()

	handler.CreateLaunchHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var body LaunchResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	parsedURL, err := url.Parse(body.URL)
	if err != nil {
		t.Fatal(err)
	}
	token := parsedURL.Query().Get("token")
	if token == "" {
		t.Fatalf("expected launch URL token, got %q", body.URL)
	}

	var stored session
	if !handler.GetSession(sessionPrefix, token, &stored) {
		t.Fatal("expected stored rabbitmq session")
	}
	if stored.Username != "user" || stored.Password != "rabbit-secret" {
		t.Fatalf("unexpected stored credentials: username=%q password=%q", stored.Username, stored.Password)
	}
}

func TestCreateLaunchHandlerUsesConfiguredDefaultUsernameWhenSecretOmitsUsername(t *testing.T) {
	handler, err := New(Config{
		ConsoleConfig: config.RabbitMQConsoleConfig{
			Enabled:         true,
			SecretName:      "rabbitmq",
			DefaultUsername: "cms",
			SessionTTL:      "10m",
		},
		ListServices: func(envName string) []environment.Service {
			return []environment.Service{{
				Name:      "rabbitmq",
				Kind:      environment.ServiceKindRabbitMQ,
				Namespace: envName,
				Ports: []environment.ServicePort{{
					Name:     "http-stats",
					Protocol: "TCP",
					Port:     15672,
				}},
			}}
		},
		GetSecret: func(namespace, name string) (*corev1.Secret, error) {
			if namespace != "dev-cms" || name != "rabbitmq" {
				t.Fatalf("unexpected secret lookup %s/%s", namespace, name)
			}
			return &corev1.Secret{Data: map[string][]byte{
				"rabbitmq-password": []byte("rabbit-secret"),
			}}, nil
		},
		SessionStore: sessionstore.NewMemoryStore(),
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/admin/rabbitmq/console/dev-cms/launch", nil)
	rec := httptest.NewRecorder()

	handler.CreateLaunchHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected status 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var body LaunchResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	parsedURL, err := url.Parse(body.URL)
	if err != nil {
		t.Fatal(err)
	}

	var stored session
	if !handler.GetSession(sessionPrefix, parsedURL.Query().Get("token"), &stored) {
		t.Fatal("expected stored rabbitmq session")
	}
	if stored.Username != "cms" || stored.Password != "rabbit-secret" {
		t.Fatalf("unexpected stored credentials: username=%q password=%q", stored.Username, stored.Password)
	}
}

func TestResolveCredentialsNamespaceIgnoresPodNamespace(t *testing.T) {
	h := &Handler{
		ProxiedBase: console.ProxiedBase{Namespace: "admin-gateway"},
	}

	if got := h.resolveCredentialsNamespace("dev-cms"); got != "dev-cms" {
		t.Fatalf("resolveCredentialsNamespace = %q, expected service namespace", got)
	}
}

func TestProxyHandlerFallsBackToHeaderTokenWhenCookieIsMissing(t *testing.T) {
	var upstreamAuth string
	var upstreamPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamAuth = r.Header.Get("Authorization")
		upstreamPath = r.URL.Path
		_, _ = w.Write([]byte(`ok`))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/api/overview", nil)
	req.Header.Set("X-RabbitMQ-Token", "token")
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if upstreamPath != "/rabbitmq/dev-cms/api/overview" {
		t.Fatalf("expected upstream path /rabbitmq/dev-cms/api/overview, got %q", upstreamPath)
	}
	if upstreamAuth != "Basic Y21zOnJhYmJpdC1zZWNyZXQ=" {
		t.Fatalf("expected RabbitMQ Basic Auth header, got %q", upstreamAuth)
	}
}

func TestProxyHandlerRewritesRedirectLocations(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		location string
		want     string
	}{
		{name: "root from subpath", path: "/rabbitmq/dev-cms/login", location: "/", want: "/rabbitmq/dev-cms/"},
		{name: "absolute path", path: "/rabbitmq/dev-cms/", location: "/login", want: "/rabbitmq/dev-cms/login"},
		{name: "already prefixed", path: "/rabbitmq/dev-cms/", location: "/rabbitmq/dev-cms/", want: "/rabbitmq/dev-cms/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, tt.location, http.StatusFound)
			}))
			t.Cleanup(upstream.Close)

			handler := newTestHandler(t, upstream.URL)
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
			rec := httptest.NewRecorder()

			handler.ProxyHandler(rec, req, "dev-cms")

			if rec.Code != http.StatusFound {
				t.Fatalf("expected status 302, got %d", rec.Code)
			}
			if got := rec.Header().Get("Location"); got != tt.want {
				t.Fatalf("expected Location %q, got %q", tt.want, got)
			}
		})
	}
}

func TestProxyHandlerCookieRequestWithoutSlashRedirectsLocally(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusFound {
		t.Fatalf("expected status 302, got %d", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/rabbitmq/dev-cms/" {
		t.Fatalf("expected Location /rabbitmq/dev-cms/, got %q", got)
	}
	if upstreamCalled {
		t.Fatal("expected slash normalization to be handled locally without proxying upstream")
	}
}

func TestProxyHandlerTokenSetsCookieAndRedirectsOnce(t *testing.T) {
	upstreamCalled := false
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalled = true
		_, _ = w.Write([]byte("unexpected"))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms?token=token", nil)
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusFound {
		t.Fatalf("expected status 302, got %d", rec.Code)
	}
	if got := rec.Header().Get("Location"); got != "/rabbitmq/dev-cms/" {
		t.Fatalf("expected Location /rabbitmq/dev-cms/, got %q", got)
	}
	if cookie := strings.Join(rec.Result().Header.Values("Set-Cookie"), "\n"); !strings.Contains(cookie, "Path=/rabbitmq/dev-cms") {
		t.Fatalf("expected session cookie path under route prefix, got %s", cookie)
	}
	if cookie := strings.Join(rec.Result().Header.Values("Set-Cookie"), "\n"); !strings.Contains(cookie, rabbitmqSessionScriptCookie+"=token") {
		t.Fatalf("expected script-readable rabbitmq token cookie, got %s", cookie)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie to be set")
	}
	if !cookies[0].Secure {
		t.Fatalf("expected secure cookie, got %+v", cookies[0])
	}
	if upstreamCalled {
		t.Fatal("expected token request to be handled locally without proxying upstream")
	}
}

func TestProxyHandlerRewritesRabbitMQAssetPaths(t *testing.T) {
	t.Setenv("GATEWAY_RABBITMQ_BOOTSTRAP_ASSET_VERSION", "test-build")
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><script src="js/oidc-oauth/bootstrap.js" type="module"></script><script src="/rabbitmq/js/jquery-3.5.1.min.js"></script><script src="/js/main.js"></script><link href="/css/main.css" rel="stylesheet"></head><body><img src="/img/rabbit.png"><form action="/login"></form></body></html>`))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/", nil)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, expected := range []string{
		`<head><script src="/rabbitmq/dev-cms/js/gateway-auth.js"></script><script src="/rabbitmq/dev-cms/js/gateway-prefix.js"></script>`,
		`src="js/oidc-oauth/bootstrap.js?v=test-build"`,
		`src="/rabbitmq/dev-cms/js/jquery-3.5.1.min.js"`,
		`src="/rabbitmq/dev-cms/js/main.js"`,
		`href="/rabbitmq/dev-cms/css/main.css"`,
		`src="/rabbitmq/dev-cms/img/rabbit.png"`,
		`action="/rabbitmq/dev-cms/login"`,
		`<script src="/rabbitmq/dev-cms/js/oidc-oauth/oauth-fallback.js"></script><script src="/rabbitmq/dev-cms/js/main.js">`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected rewritten HTML to contain %s, got %s", expected, body)
		}
	}
	if script := string(rabbitMQGatewayPrefixScriptBody("/rabbitmq/dev-cms")); !strings.Contains(script, "X-RabbitMQ-Token") || !strings.Contains(script, rabbitmqSessionScriptCookie) {
		t.Fatalf("expected gateway prefix script to forward rabbitmq token header, got %s", script)
	}
	if strings.Contains(body, `"/rabbitmq/js/`) {
		t.Fatalf("expected bare /rabbitmq asset paths to be rewritten, got %s", body)
	}
	if strings.Contains(body, `window.oauth = window.oauth || {enabled: false};`) {
		t.Fatalf("expected rewritten HTML to avoid CSP-blocked inline oauth fallback, got %s", body)
	}
}

func TestProxyHandlerDoesNotReuseUpstreamETagForRewrittenHTML(t *testing.T) {
	t.Setenv("GATEWAY_RABBITMQ_BOOTSTRAP_ASSET_VERSION", "dev")
	var upstreamIfNoneMatch string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamIfNoneMatch = r.Header.Get("If-None-Match")
		if upstreamIfNoneMatch != "" {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		w.Header().Set("ETag", `"4222003525"`)
		w.Header().Set("Last-Modified", "Tue, 02 Jun 2026 18:00:00 GMT")
		_, _ = w.Write([]byte(`<html><head><script src="js/oidc-oauth/bootstrap.js" type="module"></script><script src="/js/main.js"></script></head></html>`))
	}))
	t.Cleanup(upstream.Close)

	handler := newTestHandler(t, upstream.URL)
	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/", nil)
	req.Header.Set("If-None-Match", `"4222003525"`)
	req.AddCookie(&http.Cookie{Name: rabbitmqSessionCookie, Value: "token"})
	rec := httptest.NewRecorder()

	handler.ProxyHandler(rec, req, "dev-cms")

	if upstreamIfNoneMatch != "" {
		t.Fatalf("expected gateway to strip If-None-Match for rewritten RabbitMQ HTML, got %q", upstreamIfNoneMatch)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("expected rewritten HTML status 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("expected Cache-Control no-store, got %q", got)
	}
	if got := rec.Header().Get("ETag"); got != "" {
		t.Fatalf("expected rewritten HTML ETag to be removed, got %q", got)
	}
	if got := rec.Header().Get("Last-Modified"); got != "" {
		t.Fatalf("expected rewritten HTML Last-Modified to be removed, got %q", got)
	}
	if !strings.Contains(rec.Body.String(), `src="js/oidc-oauth/bootstrap.js?v=dev"`) {
		t.Fatalf("expected rewritten HTML with cache-busted bootstrap script, got %s", rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<script src="/rabbitmq/dev-cms/js/gateway-prefix.js"></script>`) {
		t.Fatalf("expected gateway prefix script injection for rewritten HTML")
	}
	if !strings.Contains(body, `<script src="/rabbitmq/dev-cms/js/gateway-auth.js"></script>`) {
		t.Fatalf("expected gateway auth script injection for rewritten HTML")
	}
	if !strings.Contains(body, `<script src="/rabbitmq/dev-cms/js/oidc-oauth/oauth-fallback.js"></script>`) {
		t.Fatalf("expected oauth fallback script injection for rewritten HTML")
	}
	authInjected := strings.Index(body, `<script src="/rabbitmq/dev-cms/js/gateway-auth.js"></script>`)
	prefixInjected := strings.Index(body, `<script src="/rabbitmq/dev-cms/js/gateway-prefix.js"></script>`)
	bootstrap := strings.Index(body, `src="js/oidc-oauth/bootstrap.js`)
	injected := strings.Index(body, `<script src="/rabbitmq/dev-cms/js/oidc-oauth/oauth-fallback.js"></script>`)
	main := strings.Index(body, `<script src="/rabbitmq/dev-cms/js/main.js">`)
	if authInjected < 0 || prefixInjected < 0 || bootstrap < 0 || injected < 0 || main < 0 || authInjected > prefixInjected || prefixInjected > bootstrap || injected > main {
		t.Fatalf("expected gateway auth, prefix, and oauth fallback to be injected before main.js, got %q", body)
	}
	if strings.Contains(body, `window.oauth = window.oauth || {enabled: false};`) {
		t.Fatalf("expected rewritten HTML to avoid CSP-blocked inline oauth fallback, got %q", body)
	}
}

func TestRewriteRabbitMQHTMLDoesNotDuplicateBootstrapCacheBuster(t *testing.T) {
	t.Setenv("GATEWAY_RABBITMQ_BOOTSTRAP_ASSET_VERSION", "test-build")

	input := `<script src="js/oidc-oauth/bootstrap.js?v=existing" type="module"></script>`
	got := rewriteRabbitMQHTML(input, "/rabbitmq/dev-cms")

	if got != input {
		t.Fatalf("expected existing bootstrap query to be preserved, got %s", got)
	}
}

func newTestHandler(t *testing.T, upstreamURL string) *Handler {
	return newTestHandlerWithTransport(t, upstreamURL, nil)
}

func newTestHandlerWithTransport(t *testing.T, upstreamURL string, transport http.RoundTripper) *Handler {
	t.Helper()
	parsed, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatal(err)
	}
	host, portValue, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portValue)
	if err != nil {
		t.Fatal(err)
	}

	handler, err := New(Config{
		ConsoleConfig: config.RabbitMQConsoleConfig{Enabled: true},
		SessionStore:  sessionstore.NewMemoryStore(),
		Transport:     transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	testSession := session{
		Environment: "dev-cms",
		Host:        host,
		Port:        int32(port),
		Username:    "cms",
		Password:    "rabbit-secret",
		ExpiresAt:   time.Now().Add(time.Minute),
	}
	if err := handler.StoreSession(context.Background(), sessionPrefix, "token", testSession, time.Until(testSession.ExpiresAt)); err != nil {
		t.Fatal(err)
	}
	return handler
}

func newTestLaunchHandlerWithServices(t *testing.T, cfg config.RabbitMQConsoleConfig, services []environment.Service) *Handler {
	t.Helper()
	sessionStore := sessionstore.NewMemoryStore()
	handler, err := New(Config{
		ConsoleConfig: cfg,
		ListServices: func(environment string) []environment.Service {
			return services
		},
		SessionStore: sessionStore,
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler
}
