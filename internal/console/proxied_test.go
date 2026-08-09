package console

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"text/template"
	"time"

	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
)

type proxiedTestSession struct {
	Environment string    `json:"environment"`
	Value       string    `json:"value"`
	ExpiresAt   time.Time `json:"expiresAt"`
}

func TestProxiedBaseStoreAndGetSession(t *testing.T) {
	store := sessionstore.NewMemoryStore()
	base := ProxiedBase{SessionStore: store}
	want := proxiedTestSession{Environment: "dev", Value: "ok", ExpiresAt: time.Now().Add(time.Minute)}

	if err := base.StoreSession(context.Background(), "p:", "token", want, time.Minute); err != nil {
		t.Fatalf("StoreSession() error = %v", err)
	}
	var got proxiedTestSession
	if !base.GetSession("p:", "token", &got) {
		t.Fatal("GetSession() = false")
	}
	if got.Environment != want.Environment || got.Value != want.Value {
		t.Fatalf("GetSession() = %#v, want %#v", got, want)
	}
}

func TestProxiedBaseGetSessionDeletesExpiredOrInvalid(t *testing.T) {
	store := sessionstore.NewMemoryStore()
	base := ProxiedBase{SessionStore: store}
	expired := proxiedTestSession{Environment: "dev", ExpiresAt: time.Now().Add(-time.Minute)}
	payload, err := json.Marshal(expired)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(context.Background(), "p:expired", payload, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := store.Set(context.Background(), "p:invalid", []byte("{"), time.Minute); err != nil {
		t.Fatal(err)
	}

	var got proxiedTestSession
	if base.GetSession("p:", "expired", &got) {
		t.Fatal("expired GetSession() = true")
	}
	if base.GetSession("p:", "invalid", &got) {
		t.Fatal("invalid GetSession() = true")
	}
	if _, err := store.Get(context.Background(), "p:expired"); err != sessionstore.ErrNotFound {
		t.Fatalf("expired session should be deleted, err = %v", err)
	}
	if _, err := store.Get(context.Background(), "p:invalid"); err != sessionstore.ErrNotFound {
		t.Fatalf("invalid session should be deleted, err = %v", err)
	}
}

func TestProxiedBaseTouchSession(t *testing.T) {
	store := sessionstore.NewMemoryStore()
	base := ProxiedBase{SessionStore: store}
	expiresAt := time.Now().Add(time.Minute)
	if err := base.StoreSession(context.Background(), "p:", "token", proxiedTestSession{
		Environment: "dev",
		Value:       "old",
		ExpiresAt:   expiresAt,
	}, time.Minute); err != nil {
		t.Fatal(err)
	}

	nextExpiry := time.Now().Add(2 * time.Minute)
	base.TouchSession("p:", "token", func(payload []byte) []byte {
		var value proxiedTestSession
		if err := json.Unmarshal(payload, &value); err != nil {
			t.Fatal(err)
		}
		value.Value = "new"
		value.ExpiresAt = nextExpiry
		next, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return next
	})

	var got proxiedTestSession
	if !base.GetSession("p:", "token", &got) {
		t.Fatal("GetSession() = false")
	}
	if got.Value != "new" || !got.ExpiresAt.Equal(nextExpiry) {
		t.Fatalf("touched session = %#v", got)
	}
}

func TestProxiedBaseResolveSecretName(t *testing.T) {
	tmpl, err := template.New("secret").Parse("{{ .Environment }}-{{ .Namespace }}")
	if err != nil {
		t.Fatal(err)
	}
	base := ProxiedBase{NameTemplate: tmpl}

	got, err := base.ResolveSecretName("static", "dev", "dev-cms")
	if err != nil {
		t.Fatalf("ResolveSecretName(static) error = %v", err)
	}
	if got != "static" {
		t.Fatalf("ResolveSecretName(static) = %q", got)
	}

	got, err = base.ResolveSecretName("", "dev", "dev-cms")
	if err != nil {
		t.Fatalf("ResolveSecretName(template) error = %v", err)
	}
	if got != "dev-dev-cms" {
		t.Fatalf("ResolveSecretName(template) = %q", got)
	}

	empty := ProxiedBase{}
	_, err = empty.ResolveSecretName("", "dev", "dev-cms")
	if err == nil || !strings.Contains(err.Error(), "secret name is not configured") {
		t.Fatalf("expected missing secret name error, got %v", err)
	}
}
