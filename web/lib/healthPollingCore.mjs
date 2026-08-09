export const defaultHealthPollingIntervalMs = 60000;
export const minimumHealthPollingIntervalMs = 5000;

export function resolveHealthPollingInterval(value, fallback = defaultHealthPollingIntervalMs) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return fallback;
  }
  return Math.max(minimumHealthPollingIntervalMs, Math.floor(parsed));
}

export function deriveOperationalHealthState(status, error) {
  if (error) {
    return 'failed';
  }

  if (!status) {
    return 'degraded';
  }

  if (status.kubernetes?.enabled && !status.kubernetes?.available) {
    return 'degraded';
  }

  return 'healthy';
}
