package session

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/Alexandr-Zayats/multi-environment-admin-gateway-platform/internal/metrics"
	"go.uber.org/zap"
)

const fallbackHealthCheckInterval = 30 * time.Second

// FallbackStore delegates to primary (Redis) and switches to secondary (memory)
// on any primary error. A background goroutine pings primary every 30s and
// restores it when it recovers.
type FallbackStore struct {
	primary   Store
	secondary Store
	healthy   atomic.Bool
	logger    *zap.Logger
}

func NewFallbackStore(ctx context.Context, primary, secondary Store, logger *zap.Logger) *FallbackStore {
	fs := &FallbackStore{
		primary:   primary,
		secondary: secondary,
		logger:    logger,
	}
	fs.healthy.Store(true)
	metrics.SetSessionStoreMode("redis")

	go fs.healthLoop(ctx)
	return fs
}

func (fs *FallbackStore) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	if fs.healthy.Load() {
		if err := fs.primary.Set(ctx, key, value, ttl); err != nil {
			fs.markUnhealthy(err)
			return fs.secondary.Set(ctx, key, value, ttl)
		}
		return nil
	}
	return fs.secondary.Set(ctx, key, value, ttl)
}

func (fs *FallbackStore) Get(ctx context.Context, key string) ([]byte, error) {
	if fs.healthy.Load() {
		val, err := fs.primary.Get(ctx, key)
		if err != nil && err != ErrNotFound {
			fs.markUnhealthy(err)
			return fs.secondary.Get(ctx, key)
		}
		return val, err
	}
	return fs.secondary.Get(ctx, key)
}

func (fs *FallbackStore) Touch(ctx context.Context, key string, ttl time.Duration) error {
	if fs.healthy.Load() {
		if err := fs.primary.Touch(ctx, key, ttl); err != nil && err != ErrNotFound {
			fs.markUnhealthy(err)
			return fs.secondary.Touch(ctx, key, ttl)
		} else {
			return err
		}
	}
	return fs.secondary.Touch(ctx, key, ttl)
}

func (fs *FallbackStore) Delete(ctx context.Context, key string) error {
	if fs.healthy.Load() {
		if err := fs.primary.Delete(ctx, key); err != nil {
			fs.markUnhealthy(err)
			return fs.secondary.Delete(ctx, key)
		}
		return nil
	}
	return fs.secondary.Delete(ctx, key)
}

func (fs *FallbackStore) List(ctx context.Context, prefix string) (map[string][]byte, error) {
	if fs.healthy.Load() {
		val, err := fs.primary.List(ctx, prefix)
		if err != nil {
			fs.markUnhealthy(err)
			return fs.secondary.List(ctx, prefix)
		}
		return val, nil
	}
	return fs.secondary.List(ctx, prefix)
}

func (fs *FallbackStore) Ping(ctx context.Context) error {
	if fs.healthy.Load() {
		if err := fs.primary.Ping(ctx); err != nil {
			fs.markUnhealthy(err)
		} else {
			return nil
		}
	}
	// Memory fallback is always available
	return fs.secondary.Ping(ctx)
}

func (fs *FallbackStore) Close() error {
	_ = fs.secondary.Close()
	return fs.primary.Close()
}

func (fs *FallbackStore) markUnhealthy(err error) {
	if fs.healthy.CompareAndSwap(true, false) {
		fs.logger.Warn("session: Redis unavailable, switching to in-memory fallback", zap.Error(err))
		metrics.SetSessionStoreMode("memory")
	}
}

func (fs *FallbackStore) markHealthy() {
	if fs.healthy.CompareAndSwap(false, true) {
		fs.logger.Info("session: Redis recovered, switching back to primary store")
		metrics.SetSessionStoreMode("redis")
	}
}

func (fs *FallbackStore) healthLoop(ctx context.Context) {
	ticker := time.NewTicker(fallbackHealthCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := fs.primary.Ping(pingCtx)
			cancel()
			if err == nil {
				fs.markHealthy()
			} else if fs.healthy.Load() {
				fs.markUnhealthy(err)
			}
		}
	}
}
