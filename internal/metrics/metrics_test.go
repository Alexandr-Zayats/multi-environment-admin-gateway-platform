package metrics

import (
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestProxyCacheMetrics(t *testing.T) {
	beforeHits := testutil.ToFloat64(proxyCacheHitsTotal)
	beforeMisses := testutil.ToFloat64(proxyCacheMissesTotal)

	RecordProxyCacheHit()
	RecordProxyCacheMiss()
	SetProxyCacheActiveRoutes(7)
	SetProxyCacheLastRebuildTimestamp(time.Unix(1716979200, 0).UTC())

	if got := testutil.ToFloat64(proxyCacheHitsTotal); got != beforeHits+1 {
		t.Fatalf("expected cache hits to increment to %v, got %v", beforeHits+1, got)
	}
	if got := testutil.ToFloat64(proxyCacheMissesTotal); got != beforeMisses+1 {
		t.Fatalf("expected cache misses to increment to %v, got %v", beforeMisses+1, got)
	}
	if got := testutil.ToFloat64(proxyCacheActiveRoutes); got != 7 {
		t.Fatalf("expected active routes gauge to be 7, got %v", got)
	}
	if got := testutil.ToFloat64(proxyCacheLastRebuildTimestamp); got != 1716979200 {
		t.Fatalf("expected last rebuild timestamp to be 1716979200, got %v", got)
	}
}

func TestInformerMetrics(t *testing.T) {
	beforeRestarts := testutil.ToFloat64(informerWatchdogRestartsTotal.WithLabelValues("service"))

	SetInformerLastEventAge("service", 12.5)
	SetInformerSynced("service", true)
	RecordInformerWatchdogRestart("service")
	if got := testutil.ToFloat64(informerLastEventAge.WithLabelValues("service")); got != 12.5 {
		t.Fatalf("expected informer last event age to be 12.5, got %v", got)
	}
	if got := testutil.ToFloat64(informerSynced.WithLabelValues("service")); got != 1 {
		t.Fatalf("expected informer synced gauge to be 1, got %v", got)
	}
	if got := testutil.ToFloat64(informerWatchdogRestartsTotal.WithLabelValues("service")); got != beforeRestarts+1 {
		t.Fatalf("expected informer watchdog restarts to increment to %v, got %v", beforeRestarts+1, got)
	}

	SetInformerSynced("service", false)
	if got := testutil.ToFloat64(informerSynced.WithLabelValues("service")); got != 0 {
		t.Fatalf("expected informer synced gauge to be 0, got %v", got)
	}
}
