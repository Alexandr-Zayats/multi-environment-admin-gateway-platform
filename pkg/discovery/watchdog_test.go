package discovery

import (
	"context"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestInformerEventIsStale(t *testing.T) {
	now := time.Date(2026, 5, 29, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		lastEventAt time.Time
		staleAfter  time.Duration
		want        bool
	}{
		{
			name:        "recent event is healthy",
			lastEventAt: now.Add(-9 * time.Minute),
			staleAfter:  10 * time.Minute,
			want:        false,
		},
		{
			name:        "old event is stale",
			lastEventAt: now.Add(-11 * time.Minute),
			staleAfter:  10 * time.Minute,
			want:        true,
		},
		{
			name:        "zero event does not restart before first sync",
			lastEventAt: time.Time{},
			staleAfter:  10 * time.Minute,
			want:        false,
		},
		{
			name:        "disabled stale duration does not restart",
			lastEventAt: now.Add(-time.Hour),
			staleAfter:  0,
			want:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := informerEventIsStale(now, tt.lastEventAt, tt.staleAfter); got != tt.want {
				t.Fatalf("expected stale=%v, got %v", tt.want, got)
			}
		})
	}
}

func TestNormalizeWatchdogOptions(t *testing.T) {
	got := normalizeWatchdogOptions(WatchdogOptions{Enabled: true})
	if got.Interval != DefaultInformerWatchdogInterval {
		t.Fatalf("expected default interval %s, got %s", DefaultInformerWatchdogInterval, got.Interval)
	}
	if got.StaleAfter != DefaultInformerWatchdogStaleAfter {
		t.Fatalf("expected default stale duration %s, got %s", DefaultInformerWatchdogStaleAfter, got.StaleAfter)
	}
}

func TestApplyInformerWatchTimeout(t *testing.T) {
	opts := &metav1.ListOptions{}

	applyInformerWatchTimeout(opts)

	if opts.TimeoutSeconds == nil {
		t.Fatal("expected informer watch timeout to be set")
	}
	if *opts.TimeoutSeconds != 90 {
		t.Fatalf("expected informer watch timeout 90 seconds, got %d", *opts.TimeoutSeconds)
	}
}

func TestInformerHealthStatusUsesLastEventAge(t *testing.T) {
	tests := []struct {
		name      string
		synced    bool
		age       float64
		threshold float64
		want      string
	}{
		{name: "unsynced", synced: false, age: 0, threshold: 600, want: "unsynced"},
		{name: "fresh event", synced: true, age: 0, threshold: 600, want: "ok"},
		{name: "ok", synced: true, age: 599, threshold: 600, want: "ok"},
		{name: "stale", synced: true, age: 601, threshold: 600, want: "stale"},
		{name: "expired", synced: true, age: 1201, threshold: 600, want: "expired"},
		{name: "unknown without threshold", synced: true, age: 10, threshold: 0, want: "unknown"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := informerHealthStatus(tt.synced, tt.age, tt.threshold); got != tt.want {
				t.Fatalf("expected %s, got %s", tt.want, got)
			}
		})
	}
}

func TestInformerRestartUpdatesWatchdogDiagnostics(t *testing.T) {
	client := fake.NewSimpleClientset()
	disc := NewServiceDiscovery(client, ServiceListOptions{
		SyncTimeout: time.Second,
		Watchdog: WatchdogOptions{
			Enabled:    true,
			Interval:   time.Millisecond,
			StaleAfter: time.Minute,
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	if err := disc.Start(ctx); err != nil {
		t.Fatalf("start service discovery: %v", err)
	}
	if err := disc.restartInformer(ctx, "watchdog_stale_last_event"); err != nil {
		t.Fatalf("restart service informer: %v", err)
	}

	diagnostics := disc.Diagnostics()
	if !diagnostics.WatchdogEnabled {
		t.Fatalf("expected watchdog to be enabled in diagnostics")
	}
	if diagnostics.WatchdogRestartCount != 1 {
		t.Fatalf("expected one watchdog restart, got %d", diagnostics.WatchdogRestartCount)
	}
	if diagnostics.WatchdogLastRestartReason != "watchdog_stale_last_event" {
		t.Fatalf("expected restart reason to be recorded, got %q", diagnostics.WatchdogLastRestartReason)
	}
	if diagnostics.WatchdogLastRestartAt.IsZero() {
		t.Fatalf("expected restart timestamp to be recorded")
	}
}
