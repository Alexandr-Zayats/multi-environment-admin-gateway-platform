package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminConsoleToolFromPath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		allowed []string
		want    string
		ok      bool
	}{
		{
			name:    "rabbitmq launch endpoint",
			path:    "/api/admin/rabbitmq/console/dev-cms/launch",
			allowed: []string{"rabbitmq"},
			want:    "rabbitmq",
			ok:      true,
		},
		{
			name:    "mysql proxy endpoint",
			path:    "/api/admin/mysql/console/dev-cms/proxy/index.php",
			allowed: []string{"mysql"},
			want:    "mysql",
			ok:      true,
		},
		{
			name:    "rejects a different console tool",
			path:    "/api/admin/rabbitmq/console/dev-cms/launch",
			allowed: []string{"mysql"},
			ok:      false,
		},
		{
			name:    "ignores generic proxy path",
			path:    "/proxy/rabbitmq/dev-cms",
			allowed: []string{"rabbitmq"},
			ok:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := adminConsoleToolFromPath(tt.path, tt.allowed)
			if ok != tt.ok || got != tt.want {
				t.Fatalf("adminConsoleToolFromPath() = %q, %v; want %q, %v", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestIsRabbitMQStaticProxySuffix(t *testing.T) {
	tests := []struct {
		suffix string
		want   bool
	}{
		{suffix: "/js/oidc-oauth/bootstrap.js", want: true},
		{suffix: "/js/oidc-oauth/oauth-fallback.js", want: true},
		{suffix: "css/main.css", want: true},
		{suffix: "/img/rabbit.png", want: true},
		{suffix: "/api/overview", want: false},
		{suffix: "/", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.suffix, func(t *testing.T) {
			if got := isRabbitMQStaticProxySuffix(tt.suffix); got != tt.want {
				t.Fatalf("isRabbitMQStaticProxySuffix() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWriteHealthDiscoveryUnavailableSetsRetryAfter(t *testing.T) {
	recorder := httptest.NewRecorder()

	writeHealthDiscoveryUnavailable(recorder)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected %d, got %d", http.StatusServiceUnavailable, recorder.Code)
	}
	if got := recorder.Header().Get("Retry-After"); got != healthRetryAfterSeconds {
		t.Fatalf("Retry-After = %q, want %q", got, healthRetryAfterSeconds)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}

	var payload map[string]string
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if payload["error"] != "health discovery is unavailable" || payload["hint"] == "" {
		t.Fatalf("unexpected payload: %#v", payload)
	}
}
