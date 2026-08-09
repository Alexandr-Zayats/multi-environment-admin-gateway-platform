package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	authpkg "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/auth"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/config"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/pkg/discovery"
)

type readinessInformerDependency struct {
	Name        string
	Diagnostics func() discovery.InformerDiagnostics
}

func readinessPayload(ctx context.Context, cfg *config.Config, store session.Store, informers []readinessInformerDependency) (int, map[string]any) {
	ready := true
	checks := map[string]any{}

	informerChecks := map[string]any{}
	for _, informer := range informers {
		if informer.Name == "" || informer.Diagnostics == nil {
			continue
		}
		diagnostics := informer.Diagnostics()
		status := "ok"
		if !diagnostics.Synced {
			status = "unsynced"
			ready = false
		}
		informerChecks[informer.Name] = map[string]any{
			"status":                 status,
			"synced":                 diagnostics.Synced,
			"lastSyncAt":             diagnostics.LastSyncAt,
			"lastEventAt":            diagnostics.LastEventAt,
			"lastEventAgeSeconds":    diagnostics.LastEventAgeSeconds,
			"staleThresholdSeconds":  diagnostics.StaleThresholdSeconds,
			"watchdogRestartCount":   diagnostics.WatchdogRestartCount,
			"watchdogLastRestartAt":  diagnostics.WatchdogLastRestartAt,
			"watchdogLastRestartWhy": diagnostics.WatchdogLastRestartReason,
		}
	}
	checks["informers"] = informerChecks

	sessionStatus := "disabled"
	sessionBackend := ""
	if cfg != nil {
		sessionBackend = strings.ToLower(strings.TrimSpace(cfg.Session.Backend))
	}
	if sessionBackend == "redis" {
		sessionStatus = "ok"
		pingCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if store == nil {
			sessionStatus = "unavailable"
			ready = false
		} else if err := store.Ping(pingCtx); err != nil {
			sessionStatus = "unavailable"
			ready = false
			checks["sessionError"] = err.Error()
		}
	}
	checks["sessionStore"] = map[string]any{
		"backend": sessionBackend,
		"status":  sessionStatus,
	}

	statusCode := http.StatusOK
	status := "ready"
	if !ready {
		statusCode = http.StatusServiceUnavailable
		status = "unready"
	}
	return statusCode, map[string]any{
		"status": status,
		"checks": checks,
	}
}

func summarizeInformerLag(informers []discovery.InformerDiagnostics) map[string]any {
	maxAge := 0.0
	threshold := 0.0
	status := "ok"
	for _, informer := range informers {
		if informer.LastEventAgeSeconds > maxAge {
			maxAge = informer.LastEventAgeSeconds
		}
		if threshold <= 0 && informer.StaleThresholdSeconds > 0 {
			threshold = informer.StaleThresholdSeconds
		}
		status = worstInformerStatus(status, informer.Status)
	}
	return map[string]any{
		"ageSeconds":       maxAge,
		"status":           status,
		"thresholdSeconds": threshold,
	}
}

func worstInformerStatus(current, next string) string {
	rank := map[string]int{
		"ok":       0,
		"unknown":  1,
		"stale":    2,
		"unsynced": 3,
		"expired":  3,
	}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

func writeForbiddenDecision(w http.ResponseWriter, decision authpkg.AccessDecision) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error":        "forbidden",
		"reason":       decision.Reason,
		"requiredTeam": decision.RequiredTeam,
		"userTeams":    decision.UserTeams,
	})
}
