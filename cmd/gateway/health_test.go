package main

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/discovery"
)

func TestReadinessPayloadReturnsUnavailableUntilInformersSync(t *testing.T) {
	status, payload := readinessPayload(context.Background(), &config.Config{}, session.NewMemoryStore(), []readinessInformerDependency{
		{
			Name: "services",
			Diagnostics: func() discovery.InformerDiagnostics {
				return discovery.InformerDiagnostics{Synced: false}
			},
		},
	})

	if status != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", status)
	}
	if payload["status"] != "unready" {
		t.Fatalf("expected unready payload, got %#v", payload)
	}
}

func TestReadinessPayloadReturnsOKWhenInformersSynced(t *testing.T) {
	status, payload := readinessPayload(context.Background(), &config.Config{}, session.NewMemoryStore(), []readinessInformerDependency{
		{
			Name: "services",
			Diagnostics: func() discovery.InformerDiagnostics {
				return discovery.InformerDiagnostics{Synced: true, LastSyncAt: time.Now().UTC()}
			},
		},
	})

	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d", status)
	}
	if payload["status"] != "ready" {
		t.Fatalf("expected ready payload, got %#v", payload)
	}
}

func TestReadinessPayloadChecksRedisSessionStore(t *testing.T) {
	cfg := &config.Config{}
	cfg.Session.Backend = "redis"

	status, payload := readinessPayload(context.Background(), cfg, failingSessionStore{}, nil)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d", status)
	}
	if payload["status"] != "unready" {
		t.Fatalf("expected unready payload, got %#v", payload)
	}
}

type failingSessionStore struct{}

func (failingSessionStore) Set(context.Context, string, []byte, time.Duration) error {
	return nil
}

func (failingSessionStore) Get(context.Context, string) ([]byte, error) {
	return nil, session.ErrNotFound
}

func (failingSessionStore) Touch(context.Context, string, time.Duration) error {
	return nil
}

func (failingSessionStore) Delete(context.Context, string) error {
	return nil
}

func (failingSessionStore) List(context.Context, string) (map[string][]byte, error) {
	return map[string][]byte{}, nil
}

func (failingSessionStore) Ping(context.Context) error {
	return errors.New("redis unavailable")
}

func (failingSessionStore) Close() error {
	return nil
}
