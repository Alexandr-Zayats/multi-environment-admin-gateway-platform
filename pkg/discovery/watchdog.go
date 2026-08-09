package discovery

import (
	"context"
	"time"

	"go.uber.org/zap"
)

const (
	DefaultInformerWatchdogInterval   = time.Minute
	DefaultInformerWatchdogStaleAfter = 2 * time.Minute
)

type WatchdogOptions struct {
	Enabled    bool
	Interval   time.Duration
	StaleAfter time.Duration
}

func normalizeWatchdogOptions(opts WatchdogOptions) WatchdogOptions {
	if opts.Interval <= 0 {
		opts.Interval = DefaultInformerWatchdogInterval
	}
	if opts.StaleAfter <= 0 {
		opts.StaleAfter = DefaultInformerWatchdogStaleAfter
	}
	return opts
}

func informerEventIsStale(now, lastEventAt time.Time, staleAfter time.Duration) bool {
	if staleAfter <= 0 || lastEventAt.IsZero() {
		return false
	}
	return now.Sub(lastEventAt) > staleAfter
}

func startInformerWatchdog(
	ctx context.Context,
	name string,
	opts WatchdogOptions,
	logger *zap.Logger,
	lastEventAt func() time.Time,
	restartCount func() int,
	restart func(context.Context, string) error,
) {
	opts = normalizeWatchdogOptions(opts)
	if !opts.Enabled {
		return
	}

	logger.Info("informer watchdog started",
		zap.String("informer", name),
		zap.Duration("interval", opts.Interval),
		zap.Duration("stale_after", opts.StaleAfter),
	)

	ticker := time.NewTicker(opts.Interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				logger.Info("informer watchdog stopped", zap.String("informer", name))
				return
			case now := <-ticker.C:
				lastEvent := lastEventAt()
				if !informerEventIsStale(now.UTC(), lastEvent, opts.StaleAfter) {
					continue
				}

				restartNumber := 1
				if restartCount != nil {
					restartNumber = restartCount() + 1
				}
				lastEventAge := now.UTC().Sub(lastEvent)
				logger.Error("informer watchdog triggered restart",
					zap.String("informer", name),
					zap.Time("last_event_at", lastEvent),
					zap.Duration("last_event_age", lastEventAge),
					zap.Duration("stale_after", opts.StaleAfter),
					zap.Int("restart_count", restartNumber),
				)
				if err := restart(ctx, "watchdog_stale_last_event"); err != nil && ctx.Err() == nil {
					logger.Error("informer watchdog restart failed",
						zap.String("informer", name),
						zap.Error(err),
					)
				}
			}
		}
	}()
}
