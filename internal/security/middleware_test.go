package security

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"
)

func TestSecurityHeaders(t *testing.T) {
	h := SecurityHeaders(MiddlewareConfig{
		Enabled:              true,
		CSP:                  "default-src 'self'",
		FrameOptions:         "DENY",
		ReferrerPolicy:       "no-referrer",
		PermissionsPolicy:    "geolocation=()",
		ContentTypeNoSniff:   true,
		HSTSSeconds:          60,
		MaxHeaderValueLength: 1024,
	})

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)

	if got := rec.Result().Header.Get("Content-Security-Policy"); got != "default-src 'self'" {
		t.Fatalf("unexpected CSP: %s", got)
	}
	if got := rec.Result().Header.Get("X-Frame-Options"); got != "DENY" {
		t.Fatalf("unexpected X-Frame-Options: %s", got)
	}
	if got := rec.Result().Header.Get("Referrer-Policy"); got != "no-referrer" {
		t.Fatalf("unexpected Referrer-Policy: %s", got)
	}
	if got := rec.Result().Header.Get("Permissions-Policy"); got != "geolocation=()" {
		t.Fatalf("unexpected Permissions-Policy: %s", got)
	}
	if got := rec.Result().Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("unexpected X-Content-Type-Options: %s", got)
	}
}

func TestSecurityHeadersAllowUnsafeEvalOnlyForRabbitMQ(t *testing.T) {
	h := SecurityHeaders(MiddlewareConfig{
		Enabled: true,
		CSP:     "default-src 'self'; script-src 'self'; connect-src 'self'",
	})

	rabbitReq := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/", nil)
	rabbitRec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rabbitRec, rabbitReq)

	if got := rabbitRec.Result().Header.Get("Content-Security-Policy"); got != "default-src 'self'; script-src 'self' 'unsafe-eval'; connect-src 'self'" {
		t.Fatalf("unexpected RabbitMQ CSP: %s", got)
	}

	apiReq := httptest.NewRequest(http.MethodGet, "/api/environments", nil)
	apiRec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(apiRec, apiReq)

	if got := apiRec.Result().Header.Get("Content-Security-Policy"); got != "default-src 'self'; script-src 'self'; connect-src 'self'" {
		t.Fatalf("unexpected non-RabbitMQ CSP: %s", got)
	}
}

func TestSecurityHeadersDoesNotDuplicateRabbitMQUnsafeEval(t *testing.T) {
	h := SecurityHeaders(MiddlewareConfig{
		Enabled: true,
		CSP:     "default-src 'self'; script-src 'self' 'unsafe-eval'; connect-src 'self'",
	})

	req := httptest.NewRequest(http.MethodGet, "/rabbitmq/dev-cms/", nil)
	rec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)

	if got := rec.Result().Header.Get("Content-Security-Policy"); got != "default-src 'self'; script-src 'self' 'unsafe-eval'; connect-src 'self'" {
		t.Fatalf("unexpected RabbitMQ CSP: %s", got)
	}
}

func TestSecurityHeadersDisabled(t *testing.T) {
	h := SecurityHeaders(MiddlewareConfig{Enabled: false})
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)

	if got := rec.Result().Header.Get("Content-Security-Policy"); got != "" {
		t.Fatalf("unexpected CSP header: %s", got)
	}
}

func TestSanitizeHeadersRejectsCrlf(t *testing.T) {
	h := SanitizeHeaders(MiddlewareConfig{Enabled: true}, zap.NewNop())
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	req.Header.Set("X-Test", "good\r\nbad")
	rec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("request should be blocked by header sanitizer")
	})).ServeHTTP(rec, req)

	if rec.Result().StatusCode != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, rec.Result().StatusCode)
	}
}

func TestOriginValidationForStateChangingRequest(t *testing.T) {
	h := OriginValidation(MiddlewareConfig{
		Enabled:       true,
		RequireOrigin: true,
	}, zap.NewNop())

	req := httptest.NewRequest(http.MethodPost, "/api/admin/mongo", nil)
	req.Host = "example.com"
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Cookie", "session=abc")
	rec := httptest.NewRecorder()
	h(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Fatal("request should be blocked by origin policy")
	})).ServeHTTP(rec, req)

	if rec.Result().StatusCode != http.StatusForbidden {
		t.Fatalf("expected status %d, got %d", http.StatusForbidden, rec.Result().StatusCode)
	}
}

func TestRateLimitBlocksHighFrequency(t *testing.T) {
	h := RateLimit(MiddlewareConfig{
		Enabled: true,
		RateLimit: RateLimitConfig{
			Enabled:           true,
			RequestsPerMinute: 1,
			Burst:             1,
		},
	}, zap.NewNop())

	request := httptest.NewRequest(http.MethodGet, "/health", nil)
	request.RemoteAddr = "127.0.0.1:1234"
	request2 := httptest.NewRequest(http.MethodGet, "/health", nil)
	request2.RemoteAddr = "127.0.0.1:1234"

	count := 0
	fn := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		w.WriteHeader(http.StatusOK)
	})

	rec1 := httptest.NewRecorder()
	h(fn).ServeHTTP(rec1, request)
	if rec1.Result().StatusCode != http.StatusOK {
		t.Fatalf("expected first request allowed, got %d", rec1.Result().StatusCode)
	}

	rec2 := httptest.NewRecorder()
	h(fn).ServeHTTP(rec2, request2)
	if rec2.Result().StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected second request blocked, got %d", rec2.Result().StatusCode)
	}
	if count != 1 {
		t.Fatalf("expected only one handler execution, got %d", count)
	}
}
