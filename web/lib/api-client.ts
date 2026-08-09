import { isAbortError } from './abort.mjs';

const normalizeBase = (base?: string): string => {
  if (!base) {
    return '';
  }
  return base.replace(/\/$/, '');
};

const isClusterInternalHost = (host: string): boolean => {
  const hostname = host.toLowerCase();
  return (
    hostname.endsWith('.svc') ||
    hostname.includes('.svc.') ||
    (hostname !== 'localhost' && hostname !== '127.0.0.1' && !hostname.includes('.'))
  );
};

const isBrowserSafeBase = (base: string): boolean => {
  if (!base || !/^https?:\/\//.test(base) || typeof window === 'undefined') {
    return true;
  }
  try {
    const url = new URL(base);
    if (window.location.protocol === 'https:' && url.protocol === 'http:') {
      return false;
    }
    return !isClusterInternalHost(url.hostname);
  } catch {
    return false;
  }
};

const firstBrowserSafeBase = (...bases: Array<string | undefined>): string => {
  for (const base of bases) {
    const normalized = normalizeBase(base);
    if (normalized && isBrowserSafeBase(normalized)) {
      return normalized;
    }
  }
  return '/api';
};

export const GATEWAY_API_BASE = firstBrowserSafeBase(
  process.env.NEXT_PUBLIC_API_BASE,
  process.env.API_BASE,
  process.env.NEXT_PUBLIC_GATEWAY_API_URL,
);

/** Builds full URL for API endpoint path. */
export const apiUrl = (path: string): string => {
  const normalizedPath = path.startsWith('/') ? path : `/${path}`;
  return `${GATEWAY_API_BASE}${normalizedPath}`;
};

/** Типизированная ошибка API. */
export class ApiError extends Error {
  public readonly status: number;
  public readonly body: unknown;

  constructor(status: number, body: unknown) {
    super(
      typeof body === 'string'
        ? body
        : JSON.stringify(body) || `Request failed with status ${status}`,
    );
    this.name = 'ApiError';
    this.status = status;
    this.body = body;
  }
}

export const isApiError = (error: unknown): error is ApiError => error instanceof ApiError;
export const isUnauthorizedStatus = (status: number): boolean => status === 401;

const headersFromOptions = (options: RequestInit = {}): HeadersInit => {
  const headers = new Headers(options.headers || {});

  if (options.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }

  return headers;
};

const parseBody = async (response: Response): Promise<unknown> => {
  const text = await response.text();

  if (!text) {
    return text;
  }

  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
};

/** Typed API request helper with unified base URL and ApiError handling. */
export async function apiFetch<T>(path: string, options: RequestInit = {}): Promise<T | undefined> {
  let response: Response;

  try {
    response = await fetch(apiUrl(path), {
      method: options.method || 'GET',
      headers: headersFromOptions(options),
      body: options.body,
      credentials: 'include',
      signal: options.signal,
    });
  } catch (error) {
    if (isAbortError(error)) {
      return undefined;
    }
    throw error;
  }

  if (!response.ok) {
    const parsedBody = await parseBody(response);
    throw new ApiError(response.status, parsedBody);
  }

  if (response.status === 204) {
    return undefined;
  }

  return (await parseBody(response)) as T;
}
