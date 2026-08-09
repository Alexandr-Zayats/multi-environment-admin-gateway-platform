package session

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
)

// fakeStore is a controllable Store for testing.
type fakeStore struct {
	failing atomic.Bool
	inner   Store
}

func newFakeStore(failing bool) *fakeStore {
	fs := &fakeStore{inner: NewMemoryStore()}
	fs.failing.Store(failing)
	return fs
}

func (f *fakeStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if f.failing.Load() {
		return errors.New("store unavailable")
	}
	return f.inner.Set(ctx, key, value, ttl)
}

func (f *fakeStore) Get(ctx context.Context, key string) ([]byte, error) {
	if f.failing.Load() {
		return nil, errors.New("store unavailable")
	}
	return f.inner.Get(ctx, key)
}

func (f *fakeStore) Touch(ctx context.Context, key string, ttl time.Duration) error {
	if f.failing.Load() {
		return errors.New("store unavailable")
	}
	return f.inner.Touch(ctx, key, ttl)
}

func (f *fakeStore) Delete(ctx context.Context, key string) error {
	if f.failing.Load() {
		return errors.New("store unavailable")
	}
	return f.inner.Delete(ctx, key)
}

func (f *fakeStore) List(ctx context.Context, prefix string) (map[string][]byte, error) {
	if f.failing.Load() {
		return nil, errors.New("store unavailable")
	}
	return f.inner.List(ctx, prefix)
}

func (f *fakeStore) Ping(ctx context.Context) error {
	if f.failing.Load() {
		return errors.New("store unavailable")
	}
	return nil
}

func (f *fakeStore) Close() error { return nil }

func TestFallbackStore_UsesSecondaryWhenPrimaryFails(t *testing.T) {
	primary := newFakeStore(true)
	secondary := NewMemoryStore()
	ctx := context.Background()

	fs := &FallbackStore{primary: primary, secondary: secondary, logger: zap.NewNop()}
	fs.healthy.Store(true)

	if err := fs.Set(ctx, "k1", []byte("v1"), time.Minute); err != nil {
		t.Fatalf("Set should succeed via secondary: %v", err)
	}

	// primary was failing, so healthy should now be false
	if fs.healthy.Load() {
		t.Fatal("expected fallback to mark primary unhealthy after error")
	}

	val, err := fs.Get(ctx, "k1")
	if err != nil {
		t.Fatalf("Get should succeed via secondary: %v", err)
	}
	if string(val) != "v1" {
		t.Fatalf("unexpected value: %s", val)
	}
}

func TestFallbackStore_UsesPrimaryWhenHealthy(t *testing.T) {
	primary := newFakeStore(false)
	secondary := NewMemoryStore()
	ctx := context.Background()

	fs := &FallbackStore{primary: primary, secondary: secondary, logger: zap.NewNop()}
	fs.healthy.Store(true)

	if err := fs.Set(ctx, "k2", []byte("v2"), time.Minute); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !fs.healthy.Load() {
		t.Fatal("primary is working, should remain healthy")
	}

	val, err := primary.inner.Get(ctx, "k2")
	if err != nil || string(val) != "v2" {
		t.Fatalf("expected value in primary store, got err=%v val=%s", err, val)
	}
}

func TestFallbackStore_RecoveryRestoresPrimary(t *testing.T) {
	primary := newFakeStore(true)
	secondary := NewMemoryStore()

	fs := &FallbackStore{primary: primary, secondary: secondary, logger: zap.NewNop()}
	fs.healthy.Store(false)

	// simulate recovery
	primary.failing.Store(false)
	fs.markHealthy()

	if !fs.healthy.Load() {
		t.Fatal("expected healthy after recovery")
	}
}

func TestFallbackStore_GetNotFoundPassesThrough(t *testing.T) {
	primary := newFakeStore(false)
	secondary := NewMemoryStore()
	ctx := context.Background()

	fs := &FallbackStore{primary: primary, secondary: secondary, logger: zap.NewNop()}
	fs.healthy.Store(true)

	_, err := fs.Get(ctx, "missing")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if !fs.healthy.Load() {
		t.Fatal("ErrNotFound should not mark primary unhealthy")
	}
}

func TestFallbackStore_DeleteFallsBackOnError(t *testing.T) {
	primary := newFakeStore(true)
	secondary := NewMemoryStore()
	ctx := context.Background()

	_ = secondary.Set(ctx, "k3", []byte("v3"), time.Minute)

	fs := &FallbackStore{primary: primary, secondary: secondary, logger: zap.NewNop()}
	fs.healthy.Store(true)

	if err := fs.Delete(ctx, "k3"); err != nil {
		t.Fatalf("Delete should succeed via secondary: %v", err)
	}
}
