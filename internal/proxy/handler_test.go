package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestParsePath(t *testing.T) {
	environment, target, rewritten, _, err := parsePath("/api/proxy/dev/mysql/admin/ui", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "dev" || target != "mysql" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/admin/ui" {
		t.Fatalf("unexpected rewritten path: %s", rewritten)
	}
}

func TestParsePathRootBackend(t *testing.T) {
	environment, target, rewritten, _, err := parsePath("/api/proxy/dev/mysql", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "dev" || target != "mysql" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/" {
		t.Fatalf("expected root rewrite, got: %s", rewritten)
	}
}

func TestParsePathRejectsInvalidTarget(t *testing.T) {
	_, _, _, _, err := parsePath("/api/proxy/dev/../mysql", "/api/proxy")
	if err == nil {
		t.Fatal("expected path parse error for invalid target")
	}
}

func TestParsePathRejectsInvalidRewrittenPath(t *testing.T) {
	_, _, _, _, err := parsePath("/api/proxy/dev/mysql/http://evil.com", "/api/proxy")
	if err == nil {
		t.Fatal("expected path parse error for invalid rewritten path")
	}
}

func TestParseToolFirstPath(t *testing.T) {
	environment, target, rewritten, _, err := parsePath("/proxy/mysql/kan-1733/admin/ui", "/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "mysql" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/admin/ui" {
		t.Fatalf("unexpected rewritten path: %s", rewritten)
	}
}

func TestParseProxyToolFirstPathWithDefaultBase(t *testing.T) {
	environment, target, rewritten, routePrefix, err := parsePath("/proxy/mongodb/dev-cms/admin", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "dev-cms" || target != "mongodb" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/admin" {
		t.Fatalf("unexpected rewritten path: %s", rewritten)
	}
	if routePrefix != "/proxy/mongodb/dev-cms" {
		t.Fatalf("unexpected route prefix: %s", routePrefix)
	}
}

func TestParseToolFirstPathWithoutSuffix(t *testing.T) {
	environment, target, rewritten, _, err := parsePath("/proxy/rabbitmq/kan-1733", "/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "rabbitmq" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/" {
		t.Fatalf("expected root rewrite, got: %s", rewritten)
	}
}

func TestParseRabbitMQDirectPath(t *testing.T) {
	environment, target, rewritten, _, err := parsePath("/rabbitmq/kan-1733", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "rabbitmq" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/" {
		t.Fatalf("expected root rewrite, got: %s", rewritten)
	}
}

func TestParseRabbitMQDirectPathWithSubpath(t *testing.T) {
	environment, target, rewritten, _, err := parsePath("/rabbitmq/kan-1733/api", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "rabbitmq" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/api" {
		t.Fatalf("unexpected rewritten path: %s", rewritten)
	}
}

func TestParseAdminUIPath(t *testing.T) {
	environment, target, rewritten, routePrefix, err := parsePath("/admin-ui/kan-1733/", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "admin" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/" {
		t.Fatalf("expected root rewrite, got: %s", rewritten)
	}
	if routePrefix != "/admin-ui/kan-1733" {
		t.Fatalf("expected route prefix /admin-ui/kan-1733, got: %s", routePrefix)
	}
}

func TestParseAdminUIAppPathWithSuffix(t *testing.T) {
	environment, target, rewritten, routePrefix, err := parsePath("/app/admin/kan-1733/dashboard", "/api/proxy")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "admin" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/dashboard" {
		t.Fatalf("unexpected rewritten path: %s", rewritten)
	}
	if routePrefix != "/app/admin/kan-1733" {
		t.Fatalf("expected route prefix /app/admin/kan-1733, got: %s", routePrefix)
	}
}

func TestRewriteSetCookieHeader(t *testing.T) {
	raw := "session=abc; Path=/; HttpOnly; Secure"
	rewritten := rewriteSetCookieHeader(raw, "/admin-ui/kan-1733", true)
	if rewritten == raw {
		t.Fatalf("expected rewritten cookie value")
	}
	if !strings.Contains(rewritten, "Path=/admin-ui/kan-1733") {
		t.Fatalf("expected rewritten path in cookie, got: %s", rewritten)
	}
}

func TestRewriteSetCookieHeaderRewritesAdminDomain(t *testing.T) {
	raw := "session=abc; Domain=admin.kan-1733.example.com; Path=/; SameSite=None; HttpOnly"
	rewritten := rewriteSetCookieHeaderWithDomain(raw, "/admin-ui/kan-1733", "admin.tools.example.com", true)
	if !strings.Contains(rewritten, "Domain=admin.tools.example.com") {
		t.Fatalf("expected admin domain to be rewritten, got: %s", rewritten)
	}
	if !strings.Contains(rewritten, "SameSite=None") {
		t.Fatalf("expected SameSite preserved, got: %s", rewritten)
	}
	if !strings.Contains(rewritten, "Secure") {
		t.Fatalf("expected secure cookie for SameSite=None, got: %s", rewritten)
	}
}

func TestParseSubdomainAdminRoute(t *testing.T) {
	environment, target, rewritten, routePrefix, err := parsePathWithConfig(
		"/login",
		"/api/proxy",
		parsePathConfig{
			host:           "kan-1733.admin.tools.example.com",
			adminRouteMode: adminRouteModeSubdomain,
			adminRouteHost: "admin.tools.example.com",
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if environment != "kan-1733" || target != "admin" {
		t.Fatalf("unexpected environment/target: %s/%s", environment, target)
	}
	if rewritten != "/login" {
		t.Fatalf("unexpected rewritten path: %s", rewritten)
	}
	if routePrefix != "" {
		t.Fatalf("expected route prefix empty for subdomain mode, got: %s", routePrefix)
	}
}

func TestRewriteSetCookieHeaderKeepsDomainForNonAdminRoute(t *testing.T) {
	raw := "session=abc; Domain=admin.kan-1733.example.com; Path=/"
	rewritten := rewriteSetCookieHeader(raw, "/proxy/mysql/kan-1733", false)
	if !strings.Contains(rewritten, "Domain=admin.kan-1733.example.com") {
		t.Fatalf("expected non-admin domain untouched, got: %s", rewritten)
	}
}

func TestRewriteSetCookieHeaderAddsPathWhenMissing(t *testing.T) {
	raw := "session=abc"
	rewritten := rewriteSetCookieHeader(raw, "/admin-ui/kan-1733", true)
	if !strings.Contains(rewritten, "Path=/admin-ui/kan-1733") {
		t.Fatalf("expected path to be injected, got: %s", rewritten)
	}
}

func TestRewriteLocationHeader(t *testing.T) {
	reqURL, _ := url.Parse("https://gateway.local/admin-ui/kan-1733/")
	rewritten := rewriteLocationHeader("/login", reqURL.Host, "/admin-ui/kan-1733")
	if rewritten != "/admin-ui/kan-1733/login" {
		t.Fatalf("unexpected Location rewrite: %s", rewritten)
	}
}

func TestRewriteLocationHeaderKeepsRedirectsUnderToolPrefixes(t *testing.T) {
	tests := []struct {
		name        string
		location    string
		requestHost string
		routePrefix string
		expected    string
	}{
		{
			name:        "phpmyadmin absolute path",
			location:    "/index.php?route=/server/status",
			routePrefix: "/api/proxy/dev-cms/mysql",
			expected:    "/api/proxy/dev-cms/mysql/index.php?route=/server/status",
		},
		{
			name:        "mongo express relative redirect",
			location:    "login?next=/db/users",
			routePrefix: "/proxy/mongodb/dev-cms",
			expected:    "/proxy/mongodb/dev-cms/login?next=/db/users",
		},
		{
			name:        "rabbitmq same-host absolute URL",
			location:    "https://admin-gateway.dev.example.com/#/queues",
			requestHost: "admin-gateway.dev.example.com",
			routePrefix: "/rabbitmq/dev-cms",
			expected:    "/rabbitmq/dev-cms/#/queues",
		},
		{
			name:        "already prefixed path",
			location:    "/rabbitmq/dev-cms/#/overview",
			routePrefix: "/rabbitmq/dev-cms",
			expected:    "/rabbitmq/dev-cms/#/overview",
		},
		{
			name:        "external URL untouched",
			location:    "https://auth.example.com/login",
			requestHost: "admin-gateway.dev.example.com",
			routePrefix: "/proxy/mysql/dev-cms",
			expected:    "https://auth.example.com/login",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := rewriteLocationHeader(tt.location, tt.requestHost, tt.routePrefix); got != tt.expected {
				t.Fatalf("expected %q, got %q", tt.expected, got)
			}
		})
	}
}

func TestShouldRewriteHTMLResponse(t *testing.T) {
	if !shouldRewriteHTMLResponse("/admin-ui/kan-1733") {
		t.Fatalf("expected admin-ui route to require HTML rewrite")
	}
	if !shouldRewriteHTMLResponse("/app/admin/kan-1733") {
		t.Fatalf("expected app/admin route to require HTML rewrite")
	}
	if !shouldRewriteHTMLResponse("/proxy/mysql/kan-1733") {
		t.Fatalf("expected mysql route to require HTML rewrite")
	}
	if !shouldRewriteHTMLResponse("/api/proxy/kan-1733/mysql") {
		t.Fatalf("expected api proxy mysql route to require HTML rewrite")
	}
	if !shouldRewriteHTMLResponse("/rabbitmq/kan-1733") {
		t.Fatalf("expected rabbitmq route to require HTML rewrite")
	}
	if shouldRewriteHTMLResponse("") {
		t.Fatalf("did not expect rewrite without route prefix")
	}
}

func TestRewriteHTMLStringBaseHrefAndLinks(t *testing.T) {
	const input = `<html><head><base href="/"><link rel="icon" href="/favicon.ico"><script src="/app.js"></script></head><body><a href="/dashboard">Dash</a><form action="/auth/login"></form></body></html>`
	out := rewriteHTMLString(input, "/admin-ui/kan-1733")

	if !strings.Contains(out, `<base href="/admin-ui/kan-1733/">`) && !strings.Contains(out, `<base href="/admin-ui/kan-1733">`) {
		t.Fatalf("base href was not rewritten: %s", out)
	}
	if !strings.Contains(out, `href="/admin-ui/kan-1733/favicon.ico"`) {
		t.Fatalf("href was not rewritten: %s", out)
	}
	if !strings.Contains(out, `src="/admin-ui/kan-1733/app.js"`) {
		t.Fatalf("src was not rewritten: %s", out)
	}
	if !strings.Contains(out, `action="/admin-ui/kan-1733/auth/login"`) {
		t.Fatalf("action was not rewritten: %s", out)
	}
}

func TestRewriteHTMLResponseFunction(t *testing.T) {
	html := []byte(`<html><head><base href="/"><style>body{background:url('/bg.png')}</style></head></html>`)
	body, err := rewriteHTMLResponse(io.NopCloser(bytes.NewReader(html)), "/app/admin/kan-1733")
	if err != nil {
		t.Fatalf("unexpected rewrite error: %v", err)
	}
	rewritten := string(body)
	if !strings.Contains(rewritten, `base href="/app/admin/kan-1733/"`) && !strings.Contains(rewritten, `base href="/app/admin/kan-1733"`) {
		t.Fatalf("base href rewrite failed: %s", rewritten)
	}
	if !strings.Contains(rewritten, `url('/app/admin/kan-1733/bg.png')`) {
		t.Fatalf("css url rewrite failed: %s", rewritten)
	}
}

func TestRewriteHTMLStringForCommonAdminUIAbsolutePaths(t *testing.T) {
	const input = `<html><head><base href="/"><link rel="stylesheet" href="/themes/pma.css"><script src="/js/pma.js"></script><link rel="icon" href="/favicon.ico"><style>.logo{background:url(/assets/logo.png)}</style></head><body><a href="/index.php">Home</a><img src="/static/logo.svg" srcset="/static/a.png 1x, /static/b.png 2x"><form method="post" action="/login.php"></form></body></html>`
	out := rewriteHTMLString(input, "/api/proxy/dev-cms/mysql")

	for _, expected := range []string{
		`base href="/api/proxy/dev-cms/mysql`,
		`href="/api/proxy/dev-cms/mysql/themes/pma.css"`,
		`src="/api/proxy/dev-cms/mysql/js/pma.js"`,
		`href="/api/proxy/dev-cms/mysql/favicon.ico"`,
		`url(/api/proxy/dev-cms/mysql/assets/logo.png)`,
		`href="/api/proxy/dev-cms/mysql/index.php"`,
		`src="/api/proxy/dev-cms/mysql/static/logo.svg"`,
		`/api/proxy/dev-cms/mysql/static/a.png 1x`,
		`/api/proxy/dev-cms/mysql/static/b.png 2x`,
		`action="/api/proxy/dev-cms/mysql/login.php"`,
	} {
		if !strings.Contains(out, expected) {
			t.Fatalf("expected rewritten value %q in %s", expected, out)
		}
	}
}

func TestRewriteHTMLStringDoesNotDoublePrefix(t *testing.T) {
	const input = `<html><head><script src="/rabbitmq/dev-cms/js/main.js"></script></head><body><form action="/rabbitmq/dev-cms/login"></form><a href="/rabbitmq/dev-cms/#/overview">Overview</a></body></html>`
	out := rewriteHTMLString(input, "/rabbitmq/dev-cms")

	if strings.Contains(out, "/rabbitmq/dev-cms/rabbitmq/dev-cms") {
		t.Fatalf("did not expect double-prefix rewrite: %s", out)
	}
	for _, expected := range []string{
		`src="/rabbitmq/dev-cms/js/main.js"`,
		`action="/rabbitmq/dev-cms/login"`,
		`href="/rabbitmq/dev-cms/#/overview"`,
	} {
		if !strings.Contains(out, expected) {
			t.Fatalf("expected preserved prefixed value %q in %s", expected, out)
		}
	}
}

func TestInjectBaseHrefIfMissing(t *testing.T) {
	prefix := "/admin-tools/dev-phpmyadmin"

	t.Run("injects when no base href exists", func(t *testing.T) {
		html := `<html><head><title>phpMyAdmin</title></head><body></body></html>`
		out := injectBaseHrefIfMissing(html, prefix)
		expected := `<base href="/admin-tools/dev-phpmyadmin/">`
		if !strings.Contains(out, expected) {
			t.Fatalf("expected injected base href %q in %s", expected, out)
		}
	})

	t.Run("skips injection when base href already present", func(t *testing.T) {
		html := `<html><head><base href="/old/"><title>App</title></head></html>`
		out := injectBaseHrefIfMissing(html, prefix)
		if strings.Count(out, "<base ") != 1 {
			t.Fatalf("expected exactly one base tag, got: %s", out)
		}
		if strings.Contains(out, `<base href="/admin-tools`) {
			t.Fatalf("should not inject second base href: %s", out)
		}
	})

	t.Run("no-op when no head tag", func(t *testing.T) {
		html := `<html><body>no head</body></html>`
		out := injectBaseHrefIfMissing(html, prefix)
		if out != html {
			t.Fatalf("expected unchanged html, got: %s", out)
		}
	})
}

func TestRewritePMAAbsoluteURI(t *testing.T) {
	prefix := "/admin-tools/dev-phpmyadmin"

	t.Run("rewrites var assignment", func(t *testing.T) {
		html := `<script>var pma_absolute_uri = '/';</script>`
		out := rewritePMAAbsoluteURI(html, prefix)
		expected := `var pma_absolute_uri = '/admin-tools/dev-phpmyadmin/`
		if !strings.Contains(out, expected) {
			t.Fatalf("expected %q in %s", expected, out)
		}
	})

	t.Run("rewrites CommonParams.set call", func(t *testing.T) {
		html := `<script>CommonParams.set('pma_absolute_uri', '/');</script>`
		out := rewritePMAAbsoluteURI(html, prefix)
		expected := `'pma_absolute_uri', '/admin-tools/dev-phpmyadmin/`
		if !strings.Contains(out, expected) {
			t.Fatalf("expected %q in %s", expected, out)
		}
	})

	t.Run("does not double-rewrite already-prefixed URI", func(t *testing.T) {
		html := fmt.Sprintf(`<script>var pma_absolute_uri = '%s/';</script>`, prefix)
		out := rewritePMAAbsoluteURI(html, prefix)
		if strings.Count(out, prefix) != 1 {
			t.Fatalf("expected exactly one prefix occurrence, got: %s", out)
		}
	})

	t.Run("full phpMyAdmin HTML rewrite via rewriteHTMLString", func(t *testing.T) {
		html := `<html><head><title>phpMyAdmin</title></head><body>` +
			`<script>var pma_absolute_uri = '/';CommonParams.set('pma_absolute_uri', '/');</script>` +
			`<a href="/index.php">Home</a></body></html>`
		out := rewriteHTMLString(html, prefix)
		if !strings.Contains(out, `<base href="/admin-tools/dev-phpmyadmin/">`) {
			t.Fatalf("expected injected base href in: %s", out)
		}
		if !strings.Contains(out, `pma_absolute_uri = '/admin-tools/dev-phpmyadmin/`) {
			t.Fatalf("expected rewritten pma_absolute_uri assign in: %s", out)
		}
		if !strings.Contains(out, `'pma_absolute_uri', '/admin-tools/dev-phpmyadmin/`) {
			t.Fatalf("expected rewritten pma_absolute_uri set in: %s", out)
		}
		if !strings.Contains(out, `href="/admin-tools/dev-phpmyadmin/index.php"`) {
			t.Fatalf("expected rewritten href in: %s", out)
		}
	})
}

func TestIsWebSocketRequest(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/proxy/rabbitmq/kan-1733", nil)
	r.Header.Set("Connection", "keep-alive, Upgrade")
	r.Header.Set("Upgrade", "websocket")

	if !isWebSocketRequest(r) {
		t.Fatalf("expected websocket request detection to return true")
	}
}

func TestBuildReverseProxyWebSocketFlushMode(t *testing.T) {
	proxyURL, err := url.Parse("http://rabbitmq.test.svc.cluster.local:15672")
	if err != nil {
		t.Fatalf("expected parseable URL, got %v", err)
	}

	h := &handler{
		bufferPool: newProxyBufferPool(),
	}
	proxy := h.buildReverseProxy(Upstream{
		URL:         proxyURL,
		ServiceName: "rabbitmq",
		Environment: "test",
	}, "/api", true, "")

	if proxy.FlushInterval != -1 {
		t.Fatalf("expected websocket flush interval to be -1, got %v", proxy.FlushInterval)
	}
}

func TestBuildReverseProxyHTTPFlushMode(t *testing.T) {
	proxyURL, err := url.Parse("http://mysql.test.svc.cluster.local:3306")
	if err != nil {
		t.Fatalf("expected parseable URL, got %v", err)
	}

	h := &handler{
		bufferPool: newProxyBufferPool(),
	}
	proxy := h.buildReverseProxy(Upstream{
		URL:         proxyURL,
		ServiceName: "mysql",
		Environment: "test",
	}, "/api", false, "")

	if proxy.FlushInterval != 0 {
		t.Fatalf("expected http flush interval to be 0, got %v", proxy.FlushInterval)
	}
	if proxy.BufferPool == nil {
		t.Fatalf("expected proxy buffer pool to be configured")
	}
}

type stubRegistry struct {
	upstream Upstream
	err      error
}

func (s *stubRegistry) Resolve(environmentName, target string, requestedPort int32) (Upstream, error) {
	if s.err != nil {
		return Upstream{}, s.err
	}
	return s.upstream, nil
}

func TestHandlerDisabledReturnsNotFound(t *testing.T) {
	reg := &stubRegistry{}
	h, err := NewHandler(EngineConfig{
		Enabled:  false,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/proxy/dev/mysql", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, recorder.Code)
	}
}

func TestHandlerEmptyPathReturnsBadRequest(t *testing.T) {
	reg := &stubRegistry{}
	h, err := NewHandler(EngineConfig{
		Enabled:  true,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/api/proxy/dev", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, recorder.Code)
	}
}

func TestHandlerMissingRouteReturnsNotFoundMessage(t *testing.T) {
	reg := &stubRegistry{err: ErrNoServicesAvailable}
	h, err := NewHandler(EngineConfig{
		Enabled:  true,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/proxy/mysql/dev-cms", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, recorder.Code)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "route not discovered") {
		t.Fatalf("expected route not discovered message, got %s", body)
	}
}

func TestHandlerHeadReturnsNotFoundOnMissingRoute(t *testing.T) {
	reg := &stubRegistry{err: ErrNoServicesAvailable}
	h, err := NewHandler(EngineConfig{
		Enabled:  true,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodHead, "/proxy/mysql/dev-cms", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, recorder.Code)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "route not discovered") {
		t.Fatalf("expected route not discovered message, got %s", body)
	}
}

func TestHandlerHeadReturnsOKWhenRouteIsResolved(t *testing.T) {
	upstreamURL, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}

	reg := &stubRegistry{upstream: Upstream{
		URL:         upstreamURL,
		Environment: "dev-cms",
		ServiceName: "phpmyadmin",
		Port:        80,
		Target:      "mysql",
	}}
	h, err := NewHandler(EngineConfig{
		Enabled:  true,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodHead, "/proxy/mysql/dev-cms", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, recorder.Code)
	}
}

func TestHandlerHeadMatchesMissingRouteResultForGet(t *testing.T) {
	reg := &stubRegistry{err: ErrNoServicesAvailable}
	h, err := NewHandler(EngineConfig{
		Enabled:  true,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	getRequest := httptest.NewRequest(http.MethodGet, "/proxy/mysql/dev-cms", nil)
	getRecorder := httptest.NewRecorder()
	h.ServeHTTP(getRecorder, getRequest)
	if getRecorder.Code != http.StatusNotFound {
		t.Fatalf("expected GET status %d, got %d", http.StatusNotFound, getRecorder.Code)
	}

	headRequest := httptest.NewRequest(http.MethodHead, "/proxy/mysql/dev-cms", nil)
	headRecorder := httptest.NewRecorder()
	h.ServeHTTP(headRecorder, headRequest)
	if headRecorder.Code != http.StatusNotFound {
		t.Fatalf("expected HEAD status %d, got %d", http.StatusNotFound, headRecorder.Code)
	}
}

func TestHandlerNoHTTPPortReturnsNotFoundMessage(t *testing.T) {
	reg := &stubRegistry{err: ErrNoPortFound}
	h, err := NewHandler(EngineConfig{
		Enabled:  true,
		BasePath: "/api/proxy",
		Logger:   testLogger(t),
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/proxy/mysql/dev-cms", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, recorder.Code)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "route not discovered") {
		t.Fatalf("expected route not discovered message, got %s", body)
	}
}

func TestHandlerUpstreamConnectionFailureReturnsBadGateway(t *testing.T) {
	upstreamURL, err := url.Parse("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}

	reg := &stubRegistry{upstream: Upstream{
		URL:         upstreamURL,
		Environment: "dev-cms",
		ServiceName: "phpmyadmin",
		Port:        80,
		Target:      "mysql.dev-cms",
	}}
	h, err := NewHandler(EngineConfig{
		Enabled:               true,
		BasePath:              "/api/proxy",
		Logger:                testLogger(t),
		Registry:              reg,
		DialTimeout:           50_000_000,
		ResponseHeaderTimeout: 50_000_000,
	})
	if err != nil {
		t.Fatalf("unexpected handler error: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/proxy/mysql/dev-cms", nil)
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("expected status %d, got %d", http.StatusBadGateway, recorder.Code)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "upstream service unavailable") {
		t.Fatalf("expected upstream unavailable message, got %s", body)
	}
}

func testLogger(t *testing.T) *zap.Logger {
	t.Helper()
	return zap.NewNop()
}

// TestHTMLRewriteSkipsGzip verifies that the reverse proxy director sets
// Accept-Encoding: identity when a routePrefix is present, ensuring upstream
// returns uncompressed HTML that ModifyResponse can rewrite (BUG-001).
func TestHTMLRewriteSkipsGzip(t *testing.T) {
	proxyURL, err := url.Parse("http://phpmyadmin.dev-cms.svc.cluster.local:80")
	if err != nil {
		t.Fatalf("expected parseable URL, got %v", err)
	}

	h := &handler{
		bufferPool: newProxyBufferPool(),
	}

	var capturedRequest *http.Request
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedRequest = r.Clone(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	upstreamURL, _ := url.Parse(upstream.URL)
	_ = proxyURL // routePrefix drives the behaviour, not the upstream URL

	proxy := h.buildReverseProxy(Upstream{
		URL:         upstreamURL,
		ServiceName: "mysql",
		Environment: "dev-cms",
	}, "/", false, "/proxy/mysql/dev-cms")

	req := httptest.NewRequest(http.MethodGet, "/proxy/mysql/dev-cms/", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	rw := httptest.NewRecorder()
	proxy.ServeHTTP(rw, req)

	if capturedRequest == nil {
		t.Fatal("upstream never received a request")
	}
	if got := capturedRequest.Header.Get("Accept-Encoding"); got != "identity" {
		t.Errorf("expected Accept-Encoding: identity, got %q", got)
	}
}

// TestHTMLRewriteSkipsGzipAbsent verifies that Accept-Encoding is NOT forced
// when routePrefix is empty (plain backend proxy, not a tool path).
func TestHTMLRewriteSkipsGzipAbsent(t *testing.T) {
	var capturedRequest *http.Request
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedRequest = r.Clone(r.Context())
		w.WriteHeader(http.StatusOK)
	}))
	defer upstream.Close()

	upstreamURL, _ := url.Parse(upstream.URL)
	h := &handler{bufferPool: newProxyBufferPool()}

	proxy := h.buildReverseProxy(Upstream{
		URL:         upstreamURL,
		ServiceName: "backend",
		Environment: "dev",
	}, "/", false, "") // empty routePrefix — regular backend

	req := httptest.NewRequest(http.MethodGet, "/some/path", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate, br")
	rw := httptest.NewRecorder()
	proxy.ServeHTTP(rw, req)

	if capturedRequest == nil {
		t.Fatal("upstream never received a request")
	}
	if got := capturedRequest.Header.Get("Accept-Encoding"); got == "identity" {
		t.Errorf("expected original Accept-Encoding to be preserved for non-tool routes, got %q", got)
	}
}
