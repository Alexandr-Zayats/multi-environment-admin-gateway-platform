export function diagnosticsFailureMessage(error) {
  if (!error) {
    return 'The gateway could not load discovery diagnostics.';
  }

  if (typeof error === 'object' && 'status' in error && typeof error.status === 'number') {
    const body = typeof error.body === 'string' ? error.body.trim() : '';
    return body
      ? `Diagnostics endpoint returned HTTP ${error.status}: ${body}`
      : `Diagnostics endpoint returned HTTP ${error.status}.`;
  }

  if (error instanceof Error && error.message) {
    return `Diagnostics request failed: ${error.message}`;
  }

  return 'The gateway could not load discovery diagnostics.';
}

export const DEFAULT_INFORMER_STALE_WARNING_SECONDS = 600;
export const DEFAULT_INFORMER_STALE_ERROR_SECONDS = 1800;

/**
 * @param {{
 *   synced?: boolean;
 *   status?: string;
 *   signalAgeSeconds?: number;
 *   staleThresholdSeconds?: number;
 *   warningThresholdSeconds?: number;
 *   errorThresholdSeconds?: number;
 * }} options
 * @returns {'ok' | 'warning' | 'error'}
 */
export function getInformerStatus({
  synced,
  status,
  signalAgeSeconds,
  staleThresholdSeconds,
  warningThresholdSeconds = DEFAULT_INFORMER_STALE_WARNING_SECONDS,
  errorThresholdSeconds,
} = {}) {
  if (!synced || status === 'expired' || status === 'unsynced') {
    return 'error';
  }

  const warningThreshold =
    staleThresholdSeconds > 0 ? staleThresholdSeconds : warningThresholdSeconds;
  const errorThreshold =
    errorThresholdSeconds > 0
      ? errorThresholdSeconds
      : Math.max(DEFAULT_INFORMER_STALE_ERROR_SECONDS, warningThreshold * 3);
  const age =
    typeof signalAgeSeconds === 'number' && Number.isFinite(signalAgeSeconds)
      ? signalAgeSeconds
      : 0;

  if (age > errorThreshold) {
    return 'error';
  }
  if (age > warningThreshold || status === 'stale' || status === 'unknown') {
    return 'warning';
  }
  return 'ok';
}
