import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import type { OperationalStatus } from '../types/environment';
import { getOperationalStatus } from './api';
import { isAbortError } from './abort.mjs';
import {
  deriveOperationalHealthState,
  resolveHealthPollingInterval,
} from './healthPollingCore.mjs';

export type PortalHealthState = 'healthy' | 'degraded' | 'failed';

export type HealthPollingCounters = {
  requested: number;
  succeeded: number;
  failed: number;
  aborted: number;
};

type HealthPollingOptions = {
  intervalMs?: number;
};

const configuredIntervalMs = resolveHealthPollingInterval(
  process.env.NEXT_PUBLIC_STATUS_POLL_INTERVAL_MS,
);

const initialCounters: HealthPollingCounters = {
  requested: 0,
  succeeded: 0,
  failed: 0,
  aborted: 0,
};

export function useOperationalStatusPolling(options: HealthPollingOptions = {}) {
  const intervalMs = options.intervalMs || configuredIntervalMs;
  const [data, setData] = useState<OperationalStatus | undefined>(undefined);
  const [error, setError] = useState<unknown>(null);
  const [isLoading, setIsLoading] = useState(true);
  const [isFetching, setIsFetching] = useState(false);
  const [counters, setCounters] = useState<HealthPollingCounters>(initialCounters);
  const [restartToken, setRestartToken] = useState(0);
  const controllerRef = useRef<AbortController | null>(null);

  useEffect(() => {
    let stopped = false;
    let timer: ReturnType<typeof setTimeout> | null = null;

    const clearTimer = () => {
      if (timer) {
        clearTimeout(timer);
        timer = null;
      }
    };

    const run = async () => {
      if (stopped) {
        return;
      }

      clearTimer();
      if (controllerRef.current) {
        controllerRef.current.abort();
      }

      const controller = new AbortController();
      controllerRef.current = controller;
      setIsFetching(true);
      setCounters((current) => ({ ...current, requested: current.requested + 1 }));

      try {
        const result = await getOperationalStatus(controller.signal);

        if (stopped) {
          return;
        }

        if (controller.signal.aborted || !result) {
          setCounters((current) => ({ ...current, aborted: current.aborted + 1 }));
          return;
        }

        setData(result);
        setError(null);
        setCounters((current) => ({ ...current, succeeded: current.succeeded + 1 }));
      } catch (pollError) {
        if (stopped) {
          return;
        }

        if (isAbortError(pollError)) {
          setCounters((current) => ({ ...current, aborted: current.aborted + 1 }));
          return;
        }

        setError(pollError);
        setCounters((current) => ({ ...current, failed: current.failed + 1 }));
        console.warn('[environment-portal] operational status polling failed', pollError);
      } finally {
        if (controllerRef.current === controller) {
          controllerRef.current = null;
        }
        if (!stopped) {
          setIsLoading(false);
          setIsFetching(false);
          timer = setTimeout(run, intervalMs);
        }
      }
    };

    void run();

    return () => {
      stopped = true;
      clearTimer();
      if (controllerRef.current) {
        controllerRef.current.abort();
        controllerRef.current = null;
      }
    };
  }, [intervalMs, restartToken]);

  const refetch = useCallback(() => {
    if (controllerRef.current) {
      controllerRef.current.abort();
    }
    setRestartToken((current) => current + 1);
  }, []);

  const healthState = useMemo<PortalHealthState>(
    () => deriveOperationalHealthState(data, error) as PortalHealthState,
    [data, error],
  );

  return {
    data,
    error,
    isLoading,
    isFetching,
    healthState,
    intervalMs,
    counters,
    refetch,
  };
}
