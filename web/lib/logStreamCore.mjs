export const permanentLogStreamStatuses = new Set([401, 403, 404]);
export const reconnectDelaysMs = [1000, 2000, 5000, 10000, 30000];
export const MAX_RECONNECT_ATTEMPTS = reconnectDelaysMs.length;

export const websocketProtocolForPage = (pageProtocol) =>
  pageProtocol === 'https:' ? 'wss:' : 'ws:';

const isClusterInternalHost = (host) => {
  const hostname = String(host || '').toLowerCase();
  return (
    hostname.endsWith('.svc') ||
    hostname.includes('.svc.') ||
    (hostname !== 'localhost' && hostname !== '127.0.0.1' && !hostname.includes('.'))
  );
};

const browserSafeAPIBase = (apiBase, pageProtocol) => {
  if (!/^https?:\/\//.test(apiBase)) {
    return apiBase;
  }
  const url = new URL(apiBase.replace(/\/$/, ''));
  if (
    (pageProtocol === 'https:' && url.protocol === 'http:') ||
    isClusterInternalHost(url.hostname)
  ) {
    return '/api';
  }
  return apiBase;
};

export const buildLogStreamWebSocketURL = ({
  apiBase = '',
  pageProtocol = 'http:',
  pageHost = '',
  environment,
  pod,
  container,
  tail,
}) => {
  apiBase = browserSafeAPIBase(apiBase, pageProtocol);
  const query = new URLSearchParams({
    pod,
    container,
    tail: String(tail),
    follow: 'true',
  });
  const path = `/environments/${encodeURIComponent(environment)}/logs/stream?${query.toString()}`;

  if (/^https?:\/\//.test(apiBase)) {
    const url = new URL(apiBase.replace(/\/$/, ''));
    const basePath = url.pathname.replace(/\/$/, '');
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    url.pathname = `${basePath}${path.split('?')[0]}`;
    url.search = `?${query.toString()}`;
    return url.toString();
  }

  // Relative apiBase (e.g. '/api'): prepend it so the WS URL reaches the correct backend path.
  // Without this, the WS request lands on the Next.js frontend instead of the Go API.
  const basePath = apiBase.startsWith('/') ? apiBase.replace(/\/$/, '') : '';
  return `${websocketProtocolForPage(pageProtocol)}//${pageHost}${basePath}${path}`;
};

export const shouldReconnectLogStream = ({ intentionalClose, status, code }) => {
  if (intentionalClose) {
    return false;
  }
  if (permanentLogStreamStatuses.has(status)) {
    return false;
  }
  if (code === 1000 || code === 1008) {
    return false;
  }
  return true;
};

export const reconnectDelayForAttempt = (attempt) => {
  const index = Math.max(0, Math.min(Number(attempt) || 0, reconnectDelaysMs.length - 1));
  return reconnectDelaysMs[index];
};

export const hasExhaustedReconnects = (attempt) => attempt >= MAX_RECONNECT_ATTEMPTS;

export const logStreamStatusMessage = (status) => {
  switch (status) {
    case 401:
      return 'Log stream authentication failed. Sign in again and retry.';
    case 403:
      return 'You do not have permission to stream logs for this environment.';
    case 404:
      return 'Log stream endpoint, pod, or container was not found.';
    default:
      return `Log stream failed with HTTP ${status}.`;
  }
};
