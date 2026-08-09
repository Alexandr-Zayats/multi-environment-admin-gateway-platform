package console

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sessionstore "github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/session"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSpawnedBaseWaitForReady(t *testing.T) {
	k8s := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "dep", Namespace: "ns"},
		Status:     appsv1.DeploymentStatus{ReadyReplicas: 1},
	})
	base := SpawnedBase{
		K8s:              k8s,
		ReadinessTimeout: 1100 * time.Millisecond,
		ReadyErrorPrefix: "test console",
	}

	if err := base.WaitForReady(context.Background(), "ns", "dep"); err != nil {
		t.Fatalf("WaitForReady() error = %v", err)
	}
}

func TestSpawnedBaseWaitForReadyTimeout(t *testing.T) {
	k8s := fake.NewSimpleClientset(&appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "dep", Namespace: "ns"},
	})
	base := SpawnedBase{
		K8s:              k8s,
		ReadinessTimeout: time.Millisecond,
		ReadyErrorPrefix: "test console",
	}

	err := base.WaitForReady(context.Background(), "ns", "dep")
	if err == nil {
		t.Fatal("WaitForReady() error = nil")
	}
	if !strings.Contains(err.Error(), "test console instance not ready") {
		t.Fatalf("WaitForReady() error = %q", err.Error())
	}
}

func TestSpawnedBaseDeleteInstance(t *testing.T) {
	k8s := fake.NewSimpleClientset(
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "dep", Namespace: "ns"}},
		&corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "svc", Namespace: "ns"}},
	)
	base := SpawnedBase{K8s: k8s}

	if err := base.DeleteInstance(context.Background(), "ns", "dep", "svc"); err != nil {
		t.Fatalf("DeleteInstance() error = %v", err)
	}
	if err := base.DeleteInstance(context.Background(), "ns", "dep", "svc"); err != nil {
		t.Fatalf("DeleteInstance() should ignore not found, error = %v", err)
	}
}

func TestSpawnedBaseInstances(t *testing.T) {
	now := time.Now().UTC()
	base := SpawnedBase{Instances: map[string]*Instance{}}
	base.SetInstance("dev", &Instance{Environment: "dev", LastAccess: now})

	if got := base.ActiveInstanceCount(); got != 1 {
		t.Fatalf("ActiveInstanceCount() = %d, want 1", got)
	}
	base.TouchInstance("dev", now.Add(time.Minute))
	inst, ok := base.GetInstance("dev")
	if !ok {
		t.Fatal("GetInstance() ok = false")
	}
	if !inst.LastAccess.Equal(now.Add(time.Minute)) {
		t.Fatalf("LastAccess = %v, want %v", inst.LastAccess, now.Add(time.Minute))
	}
}

func TestSpawnedBaseSessions(t *testing.T) {
	store := sessionstore.NewMemoryStore()
	now := time.Now().UTC()
	base := SpawnedBase{SessionStore: store}

	setSession(t, store, "test:active", "dev", now.Add(time.Minute))
	setSession(t, store, "test:expired", "dev", now.Add(-time.Minute))
	if err := store.Set(context.Background(), "test:invalid", []byte("{"), time.Minute); err != nil {
		t.Fatalf("Set invalid session: %v", err)
	}

	if !base.HasActiveSession("dev", "test:", now) {
		t.Fatal("HasActiveSession() = false, want true")
	}
	if got := base.ActiveSessionCount("test:"); got != 1 {
		t.Fatalf("ActiveSessionCount() = %d, want 1", got)
	}

	base.CleanupExpiredSessions("test:", now.Add(2*time.Minute))
	if got := base.ActiveSessionCount("test:"); got != 0 {
		t.Fatalf("ActiveSessionCount() after cleanup = %d, want 0", got)
	}
}

func TestSpawnedBaseStart(t *testing.T) {
	base := SpawnedBase{CleanupInterval: time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	called := make(chan struct{}, 1)

	base.Start(ctx, func(context.Context) {
		select {
		case called <- struct{}{}:
		default:
		}
	})

	select {
	case <-called:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("cleanup was not called")
	}
}

func setSession(t *testing.T, store sessionstore.Store, key, env string, expiresAt time.Time) {
	t.Helper()
	payload, err := json.Marshal(struct {
		Environment string    `json:"environment"`
		ExpiresAt   time.Time `json:"expiresAt"`
	}{Environment: env, ExpiresAt: expiresAt})
	if err != nil {
		t.Fatalf("Marshal session: %v", err)
	}
	if err := store.Set(context.Background(), key, payload, time.Until(expiresAt)); err != nil {
		t.Fatalf("Set session %s: %v", key, err)
	}
}
