package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	authpkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/auth"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/discovery"
)

func TestSummarizeInformerLagUsesWorstStatusAndMaxAge(t *testing.T) {
	got := summarizeInformerLag([]discovery.InformerDiagnostics{
		{Status: "ok", LastEventAgeSeconds: 30, StaleThresholdSeconds: 600},
		{Status: "stale", LastEventAgeSeconds: 700, StaleThresholdSeconds: 600},
		{Status: "ok", LastEventAgeSeconds: 100, StaleThresholdSeconds: 600},
	})

	if got["status"] != "stale" {
		t.Fatalf("expected stale status, got %#v", got["status"])
	}
	if got["ageSeconds"] != 700.0 {
		t.Fatalf("expected max age 700, got %#v", got["ageSeconds"])
	}
	if got["thresholdSeconds"] != 600.0 {
		t.Fatalf("expected threshold 600, got %#v", got["thresholdSeconds"])
	}
}

func TestWorstInformerStatusRanksExpiredAboveStale(t *testing.T) {
	if got := worstInformerStatus("stale", "expired"); got != "expired" {
		t.Fatalf("expected expired, got %s", got)
	}
	if got := worstInformerStatus("expired", "ok"); got != "expired" {
		t.Fatalf("expected expired to remain worst, got %s", got)
	}
}

func TestWriteForbiddenDecisionIncludesRBACContext(t *testing.T) {
	recorder := httptest.NewRecorder()

	writeForbiddenDecision(recorder, authpkg.AccessDecision{
		Allowed:      false,
		Reason:       "developer role requires team membership in envpilot.io/team=platform",
		RequiredTeam: "platform",
		UserTeams:    []string{"dot"},
	})

	if recorder.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", recorder.Code)
	}

	var payload map[string]any
	if err := json.NewDecoder(recorder.Body).Decode(&payload); err != nil {
		t.Fatalf("decode forbidden payload: %v", err)
	}
	if payload["error"] != "forbidden" {
		t.Fatalf("expected forbidden error, got %#v", payload["error"])
	}
	if payload["reason"] != "developer role requires team membership in envpilot.io/team=platform" {
		t.Fatalf("unexpected reason: %#v", payload["reason"])
	}
	if payload["requiredTeam"] != "platform" {
		t.Fatalf("unexpected required team: %#v", payload["requiredTeam"])
	}
	teams, ok := payload["userTeams"].([]any)
	if !ok || len(teams) != 1 || teams[0] != "dot" {
		t.Fatalf("unexpected user teams: %#v", payload["userTeams"])
	}
}
