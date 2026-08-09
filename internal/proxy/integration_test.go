package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/environment"
)

type integrationRegistry struct {
	mu        sync.RWMutex
	upstreams map[string]Upstream
}

func newIntegrationRegistry() *integrationRegistry {
	return &integrationRegistry{upstreams: map[string]Upstream{}}
}

func (r *integrationRegistry) set(environmentName, target string, upstream Upstream) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.upstreams[environmentName+"/"+target] = upstream
}

func (r *integrationRegistry) Resolve(environmentName, target string, requestedPort int32) (Upstream, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	upstream, ok := r.upstreams[environmentName+"/"+target]
	if !ok {
		return Upstream{}, ErrNoServicesAvailable
	}
	if requestedPort > 0 && requestedPort != upstream.Port {
		return Upstream{}, ErrNoPortFound
	}
	return upstream, nil
}

func newIntegrationProxy(t *testing.T, registry Registry) http.Handler {
	t.Helper()
	handler, err := NewHandler(EngineConfig{
		Enabled:                true,
		BasePath:               "/api/proxy",
		AdminRouteMode:         "path-prefix",
		AdminRouteHost:         "admin.tools.example.com",
		AdminToolsCookieDomain: "admin.tools.example.com",
		RequestTimeout:         3 * time.Second,
		DialTimeout:            time.Second,
		ResponseHeaderTimeout:  time.Second,
		IdleConnTimeout:        time.Second,
		KeepAlive:              time.Second,
		MaxIdleConns:           8,
		MaxConnsPerHost:        8,
		Registry:               registry,
		Logger:                 testLogger(t),
	})
	if err != nil {
		t.Fatalf("create proxy handler: %v", err)
	}
	return handler
}

func TestFullPathBasedAdminUIProxyIntegration(t *testing.T) {
	var upstreamPath string
	var upstreamHeaders http.Header
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamPath = r.URL.Path
		upstreamHeaders = r.Header.Clone()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Location", "/login?next=/dashboard")
		w.Header().Add("Set-Cookie", "admin_session=abc; Domain=admin.kan-1733.dev; Path=/; SameSite=None; HttpOnly")
		_, _ = io.WriteString(w, `<html><head><base href="/"><link href="/assets/app.css"><script src="/static/app.js"></script><style>.hero{background:url('/assets/bg.png')}</style></head><body><img srcset="/assets/a.png 1x, /assets/b.png 2x"><form action="/auth/login"></form></body></html>`)
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}

	registry := newIntegrationRegistry()
	registry.set("kan-1733", "admin", Upstream{
		URL:         upstreamURL,
		Environment: "kan-1733",
		ServiceName: "admin",
		ServiceKind: environment.ServiceKindAdminUI,
		Port:        80,
		Target:      "admin",
	})

	request := httptest.NewRequest(http.MethodGet, "/admin-ui/kan-1733/dashboard", nil)
	request.Host = "admin-gateway.dev.example.com"
	request.RemoteAddr = "10.10.19.30:49152"
	request.Header.Set("Authorization", "Bearer test-token")
	request.Header.Set("Cookie", "gateway_auth=session")
	request.Header.Set("X-Forwarded-Proto", "https")
	recorder := httptest.NewRecorder()

	newIntegrationProxy(t, registry).ServeHTTP(recorder, request)
	response := recorder.Result()
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("expected 200, got %d: %s", response.StatusCode, string(body))
	}
	if upstreamPath != "/dashboard" {
		t.Fatalf("expected upstream path /dashboard, got %s", upstreamPath)
	}
	if got := upstreamHeaders.Get("Authorization"); got != "Bearer test-token" {
		t.Fatalf("expected auth forwarding, got %q", got)
	}
	if got := upstreamHeaders.Get("Cookie"); got != "gateway_auth=session" {
		t.Fatalf("expected cookie forwarding, got %q", got)
	}
	if got := upstreamHeaders.Get("X-Gateway-Environment"); got != "kan-1733" {
		t.Fatalf("expected gateway environment header, got %q", got)
	}
	if got := upstreamHeaders.Get("X-Gateway-Target"); got != "admin" {
		t.Fatalf("expected gateway target header, got %q", got)
	}
	if got := upstreamHeaders.Get("X-Forwarded-Host"); got != "admin-gateway.dev.example.com" {
		t.Fatalf("expected original forwarded host, got %q", got)
	}
	if got := upstreamHeaders.Get("X-Forwarded-Proto"); got != "https" {
		t.Fatalf("expected original forwarded proto, got %q", got)
	}

	if got := response.Header.Get("Location"); got != "/admin-ui/kan-1733/login?next=/dashboard" {
		t.Fatalf("expected rewritten Location, got %q", got)
	}
	cookie := strings.Join(response.Header.Values("Set-Cookie"), "\n")
	if !strings.Contains(cookie, "Path=/admin-ui/kan-1733") {
		t.Fatalf("expected cookie path rewrite, got %s", cookie)
	}
	if !strings.Contains(cookie, "Domain=admin.tools.example.com") {
		t.Fatalf("expected cookie domain rewrite, got %s", cookie)
	}
	if !strings.Contains(cookie, "SameSite=None") || !strings.Contains(cookie, "Secure") {
		t.Fatalf("expected browser-compatible SameSite=None secure cookie, got %s", cookie)
	}

	bodyBytes, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(bodyBytes)
	for _, expected := range []string{
		`base href="/admin-ui/kan-1733`,
		`href="/admin-ui/kan-1733/assets/app.css"`,
		`src="/admin-ui/kan-1733/static/app.js"`,
		`url('/admin-ui/kan-1733/assets/bg.png')`,
		`/admin-ui/kan-1733/assets/a.png 1x`,
		`action="/admin-ui/kan-1733/auth/login"`,
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("expected rewritten HTML asset %q in body: %s", expected, body)
		}
	}
}

func TestFullRabbitMQProxyWebSocketUpgradeIntegration(t *testing.T) {
	received := make(chan http.Header, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received <- r.Header.Clone()
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			http.Error(w, "missing websocket upgrade", http.StatusBadRequest)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unavailable", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			return
		}
		defer conn.Close() //nolint:errcheck
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nX-Upstream-Path: %s\r\n\r\n", r.URL.Path)
		_ = rw.Flush()
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := newIntegrationRegistry()
	registry.set("kan-1733", "rabbitmq", Upstream{
		URL:         upstreamURL,
		Environment: "kan-1733",
		ServiceName: "rabbitmq",
		ServiceKind: environment.ServiceKindRabbitMQ,
		Port:        15672,
		Target:      "rabbitmq.kan-1733",
	})

	proxyServer := httptest.NewServer(newIntegrationProxy(t, registry))
	defer proxyServer.Close()

	proxyURL, err := url.Parse(proxyServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("tcp", proxyURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close() //nolint:errcheck

	_, err = fmt.Fprintf(conn, "GET /rabbitmq/kan-1733/ws HTTP/1.1\r\nHost: admin-gateway.dev.example.com\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\nAuthorization: Bearer rabbit\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}

	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("expected websocket 101, got %d", response.StatusCode)
	}
	if got := response.Header.Get("X-Upstream-Path"); got != "/ws" {
		t.Fatalf("expected upstream path /ws, got %q", got)
	}

	select {
	case headers := <-received:
		if got := headers.Get("Authorization"); got != "Bearer rabbit" {
			t.Fatalf("expected authorization forwarding, got %q", got)
		}
		if got := headers.Get("X-Gateway-Environment"); got != "kan-1733" {
			t.Fatalf("expected gateway environment header, got %q", got)
		}
		if got := headers.Get("X-Gateway-Target"); got != "rabbitmq" {
			t.Fatalf("expected gateway target header, got %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for upstream websocket request")
	}
}

func TestFullToolProxyIntegrationRabbitMQAndPhpMyAdminStyleHTTP(t *testing.T) {
	var rabbitPath string
	var mysqlPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Header.Get("X-Gateway-Target") {
		case "rabbitmq":
			rabbitPath = r.URL.Path
			w.Header().Set("Set-Cookie", "rabbit=s; Path=/")
			_, _ = w.Write([]byte(`rabbitmq-ok`))
		case "mysql":
			mysqlPath = r.URL.Path
			w.Header().Set("Set-Cookie", "phpmyadmin=s; Path=/")
			_, _ = w.Write([]byte(`phpmyadmin-ok`))
		default:
			http.Error(w, "unexpected target", http.StatusBadRequest)
		}
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := newIntegrationRegistry()
	registry.set("kan-1733", "rabbitmq", Upstream{
		URL:         upstreamURL,
		Environment: "kan-1733",
		ServiceName: "rabbitmq",
		ServiceKind: environment.ServiceKindRabbitMQ,
		Port:        15672,
		Target:      "rabbitmq.kan-1733",
	})
	registry.set("kan-1733", "mysql", Upstream{
		URL:         upstreamURL,
		Environment: "kan-1733",
		ServiceName: "phpmyadmin",
		ServiceKind: environment.ServiceKindMySQL,
		Port:        80,
		Target:      "mysql.kan-1733",
	})
	proxyHandler := newIntegrationProxy(t, registry)

	rabbitReq := httptest.NewRequest(http.MethodGet, "/rabbitmq/kan-1733/api/overview", nil)
	rabbitReq.RemoteAddr = "10.10.19.30:49153"
	rabbitRec := httptest.NewRecorder()
	proxyHandler.ServeHTTP(rabbitRec, rabbitReq)
	if rabbitRec.Code != http.StatusOK || strings.TrimSpace(rabbitRec.Body.String()) != "rabbitmq-ok" {
		t.Fatalf("unexpected RabbitMQ proxy response %d: %s", rabbitRec.Code, rabbitRec.Body.String())
	}
	if rabbitPath != "/api/overview" {
		t.Fatalf("expected RabbitMQ path /api/overview, got %s", rabbitPath)
	}
	if cookie := strings.Join(rabbitRec.Result().Header.Values("Set-Cookie"), "\n"); !strings.Contains(cookie, "Path=/rabbitmq/kan-1733") {
		t.Fatalf("expected RabbitMQ cookie path rewrite, got %s", cookie)
	}

	mysqlReq := httptest.NewRequest(http.MethodGet, "/api/proxy/kan-1733/mysql/index.php", nil)
	mysqlReq.RemoteAddr = "10.10.19.30:49154"
	mysqlRec := httptest.NewRecorder()
	proxyHandler.ServeHTTP(mysqlRec, mysqlReq)
	if mysqlRec.Code != http.StatusOK || strings.TrimSpace(mysqlRec.Body.String()) != "phpmyadmin-ok" {
		t.Fatalf("unexpected phpMyAdmin-style proxy response %d: %s", mysqlRec.Code, mysqlRec.Body.String())
	}
	if mysqlPath != "/index.php" {
		t.Fatalf("expected phpMyAdmin-style path /index.php, got %s", mysqlPath)
	}
	if cookie := strings.Join(mysqlRec.Result().Header.Values("Set-Cookie"), "\n"); !strings.Contains(cookie, "Path=/api/proxy/kan-1733/mysql") {
		t.Fatalf("expected phpMyAdmin-style cookie path rewrite, got %s", cookie)
	}
}

func TestFullCommonAdminUIPathPrefixRewrites(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.Header.Get("X-Gateway-Target") {
		case "mysql":
			w.Header().Set("Location", "/index.php?route=/server/status")
			w.Header().Set("Set-Cookie", "phpmyadmin=s; Path=/; HttpOnly")
			_, _ = io.WriteString(w, `<html><head><base href="/"><link href="/themes/pma.css"><script src="/js/pma.js"></script></head><body><form action="/login.php"></form><img src="/favicon.ico"></body></html>`)
		case "mongodb":
			w.Header().Set("Location", "login?next=/db/users")
			w.Header().Set("Set-Cookie", "mongo_express=s; Path=/; HttpOnly")
			_, _ = io.WriteString(w, `<html><head><link href="/assets/mongo.css"><script src="/static/mongo.js"></script></head><body><form action="/login"></form><a href="/db/users">Users</a></body></html>`)
		case "rabbitmq":
			w.Header().Set("Location", "/#/queues")
			w.Header().Set("Set-Cookie", "rabbitmq=s; Path=/; HttpOnly")
			_, _ = io.WriteString(w, `<html><head><link href="/css/main.css"><script src="/js/main.js"></script></head><body><form action="/login"></form><img src="/img/rabbit.png"></body></html>`)
		default:
			http.Error(w, "unexpected target", http.StatusBadRequest)
		}
	}))
	defer upstream.Close()

	upstreamURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	registry := newIntegrationRegistry()
	registry.set("dev-cms", "mysql", Upstream{
		URL:         upstreamURL,
		Environment: "dev-cms",
		ServiceName: "phpmyadmin",
		ServiceKind: environment.ServiceKindMySQL,
		Port:        80,
		Target:      "mysql.dev-cms",
	})
	registry.set("dev-cms", "mongodb", Upstream{
		URL:         upstreamURL,
		Environment: "dev-cms",
		ServiceName: "mongo-express",
		ServiceKind: environment.ServiceKindMongoDB,
		Port:        8081,
		Target:      "mongodb.dev-cms",
	})
	registry.set("dev-cms", "rabbitmq", Upstream{
		URL:         upstreamURL,
		Environment: "dev-cms",
		ServiceName: "rabbitmq",
		ServiceKind: environment.ServiceKindRabbitMQ,
		Port:        15672,
		Target:      "rabbitmq.dev-cms",
	})
	proxyHandler := newIntegrationProxy(t, registry)

	tests := []struct {
		name            string
		path            string
		prefix          string
		location        string
		cookiePath      string
		expectedInBody  []string
		forbiddenInBody []string
	}{
		{
			name:       "phpmyadmin",
			path:       "/api/proxy/dev-cms/mysql/index.php",
			prefix:     "/api/proxy/dev-cms/mysql",
			location:   "/api/proxy/dev-cms/mysql/index.php?route=/server/status",
			cookiePath: "Path=/api/proxy/dev-cms/mysql",
			expectedInBody: []string{
				`base href="/api/proxy/dev-cms/mysql`,
				`href="/api/proxy/dev-cms/mysql/themes/pma.css"`,
				`src="/api/proxy/dev-cms/mysql/js/pma.js"`,
				`action="/api/proxy/dev-cms/mysql/login.php"`,
				`src="/api/proxy/dev-cms/mysql/favicon.ico"`,
			},
			forbiddenInBody: []string{`href="/themes`, `src="/js`, `action="/login.php`, `src="/favicon.ico`},
		},
		{
			name:       "mongo-express",
			path:       "/proxy/mongodb/dev-cms/",
			prefix:     "/proxy/mongodb/dev-cms",
			location:   "/proxy/mongodb/dev-cms/login?next=/db/users",
			cookiePath: "Path=/proxy/mongodb/dev-cms",
			expectedInBody: []string{
				`href="/proxy/mongodb/dev-cms/assets/mongo.css"`,
				`src="/proxy/mongodb/dev-cms/static/mongo.js"`,
				`action="/proxy/mongodb/dev-cms/login"`,
				`href="/proxy/mongodb/dev-cms/db/users"`,
			},
			forbiddenInBody: []string{`href="/assets`, `src="/static`, `action="/login"`},
		},
		{
			name:       "rabbitmq",
			path:       "/rabbitmq/dev-cms/",
			prefix:     "/rabbitmq/dev-cms",
			location:   "/rabbitmq/dev-cms/#/queues",
			cookiePath: "Path=/rabbitmq/dev-cms",
			expectedInBody: []string{
				`href="/rabbitmq/dev-cms/css/main.css"`,
				`src="/rabbitmq/dev-cms/js/main.js"`,
				`action="/rabbitmq/dev-cms/login"`,
				`src="/rabbitmq/dev-cms/img/rabbit.png"`,
			},
			forbiddenInBody: []string{`href="/css`, `src="/js`, `action="/login"`, `src="/img`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Host = "admin-gateway.dev.example.com"
			req.Header.Set("X-Forwarded-Proto", "https")
			rec := httptest.NewRecorder()
			proxyHandler.ServeHTTP(rec, req)

			response := rec.Result()
			defer response.Body.Close()
			if response.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(response.Body)
				t.Fatalf("expected 200, got %d: %s", response.StatusCode, string(body))
			}
			if got := response.Header.Get("Location"); got != tt.location {
				t.Fatalf("expected Location %q, got %q", tt.location, got)
			}
			if cookie := strings.Join(response.Header.Values("Set-Cookie"), "\n"); !strings.Contains(cookie, tt.cookiePath) {
				t.Fatalf("expected rewritten cookie path %q, got %s", tt.cookiePath, cookie)
			}

			bodyBytes, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			body := string(bodyBytes)
			if strings.Contains(body, tt.prefix+"/"+strings.TrimPrefix(tt.prefix, "/")) {
				t.Fatalf("did not expect double-prefixed body for %s: %s", tt.prefix, body)
			}
			for _, expected := range tt.expectedInBody {
				if !strings.Contains(body, expected) {
					t.Fatalf("expected %q in body: %s", expected, body)
				}
			}
			for _, forbidden := range tt.forbiddenInBody {
				if strings.Contains(body, forbidden) {
					t.Fatalf("did not expect bare path %q in body: %s", forbidden, body)
				}
			}
		})
	}
}
