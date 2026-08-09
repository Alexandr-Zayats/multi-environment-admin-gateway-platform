import type {
  ApiEnvironment,
  AdminUI,
  AdminUIInventoryItem,
  ApiService,
  DatabaseInventoryItem,
  EnvironmentHealth,
  DiscoveryDiagnostics,
  MongoDBConsoleLaunchResponse,
  MySQLConsoleLaunchResponse,
  PostgreSQLConsoleLaunchResponse,
  RabbitMQConsoleLaunchResponse,
  RedisConsoleLaunchResponse,
  OperationalStatus,
  PodSummary,
  ProxyRoutes,
  QueueInventoryItem,
  ServiceInventoryItem,
} from '../types/environment';
import type { AuthPermissions } from '../types/auth';
import { isAbortError } from './abort.mjs';
import { buildLogStreamWebSocketURL } from './logStreamCore.mjs';
import {
  apiFetch,
  apiUrl,
  ApiError,
  GATEWAY_API_BASE,
  isApiError,
  isUnauthorizedStatus,
} from './api-client';

export { ApiError, isApiError, isUnauthorizedStatus };

export type FetchOptions = {
  method?: string;
  body?: BodyInit | null;
  signal?: AbortSignal;
};

export const SESSION_EXPIRED_EVENT = 'environment-portal:session-expired';
const httpStatusMethodNotAllowed = 405;

const emitSessionExpired = (path: string, status: number) => {
  if (typeof window === 'undefined') {
    return;
  }
  window.dispatchEvent(
    new CustomEvent(SESSION_EXPIRED_EVENT, {
      detail: {
        path,
        status,
      },
    }),
  );
};

const request = async <T>(path: string, options: FetchOptions = {}): Promise<T | undefined> => {
  try {
    const response = await apiFetch<T>(path, {
      method: options.method || 'GET',
      headers: {
        ...(options.body ? { 'Content-Type': 'application/json' } : {}),
      },
      body: options.body || null,
      signal: options.signal,
    });
    return response;
  } catch (error) {
    if (isAbortError(error)) {
      return undefined;
    }

    if (error instanceof ApiError && isUnauthorizedStatus(error.status)) {
      emitSessionExpired(path, error.status);
    }
    throw error;
  }
};

export const getEnvironments = async (signal?: AbortSignal): Promise<ApiEnvironment[]> => {
  return (await request('/environments', { method: 'GET', signal })) || [];
};

export const getEnvironment = async (
  environmentName: string,
  signal?: AbortSignal,
): Promise<ApiEnvironment> => {
  const environments = await request<ApiEnvironment[]>('/environments', {
    method: 'GET',
    signal,
  });
  if (!environments) {
    return undefined as unknown as ApiEnvironment;
  }
  const environment = environments.find((item) => item.name === environmentName);

  if (!environment) {
    throw new ApiError(404, `Environment ${environmentName} not found`);
  }

  return environment;
};

export const getEnvironmentServices = async (
  environment: string,
  signal?: AbortSignal,
): Promise<ApiService[]> => {
  return (
    (await request(`/environments/${encodeURIComponent(environment)}/services`, {
      method: 'GET',
      signal,
    })) || []
  );
};

export const getEnvironmentsHealth = async (signal?: AbortSignal): Promise<EnvironmentHealth[]> => {
  return (
    (await request('/environments/health', {
      method: 'GET',
      signal,
    })) || []
  );
};

export const getEnvironmentHealth = async (
  environment: string,
  signal?: AbortSignal,
): Promise<EnvironmentHealth> => {
  return (await request(`/environments/${encodeURIComponent(environment)}/health`, {
    method: 'GET',
    signal,
  })) as EnvironmentHealth;
};

export const getEnvironmentAdminUIs = async (
  environment: string,
  signal?: AbortSignal,
): Promise<AdminUI[]> => {
  return (
    (await request(`/environments/${encodeURIComponent(environment)}/admin-ui`, {
      method: 'GET',
      signal,
    })) || []
  );
};

export const getEnvironmentPods = async (
  environment: string,
  signal?: AbortSignal,
): Promise<PodSummary[]> => {
  return (
    (await request(`/environments/${encodeURIComponent(environment)}/logs/pods`, {
      method: 'GET',
      signal,
    })) || []
  );
};

export const buildLogsWebSocketURL = (
  environment: string,
  pod: string,
  container: string,
  tail: number,
): string => {
  return buildLogStreamWebSocketURL({
    apiBase: GATEWAY_API_BASE,
    pageProtocol: typeof window !== 'undefined' ? window.location.protocol : 'http:',
    pageHost: typeof window !== 'undefined' ? window.location.host : '',
    environment,
    pod,
    container,
    tail,
  });
};

export const checkLogsWebSocketStream = async (
  environment: string,
  pod: string,
  container: string,
  tail: number,
  signal?: AbortSignal,
): Promise<void> => {
  const query = new URLSearchParams({
    pod,
    container,
    tail: String(tail),
    follow: 'true',
    probe: 'true',
  });
  await request<void>(
    `/environments/${encodeURIComponent(environment)}/logs/stream?${query.toString()}`,
    {
      method: 'GET',
      signal,
    },
  );
};

export const getProxyRoutes = async (signal?: AbortSignal): Promise<ProxyRoutes> => {
  return (
    (await request('/proxy/routes', {
      method: 'GET',
      signal,
    })) || {}
  );
};

export const checkProxyRoute = async (path: string, signal?: AbortSignal): Promise<void> => {
  for (let attempt = 0; attempt < 2; attempt++) {
    let response: Response;

    try {
      response = await fetch(apiUrl(path), {
        method: 'HEAD',
        credentials: 'include',
        signal,
      });
    } catch (error) {
      if (isAbortError(error)) {
        return;
      }
      throw error;
    }

    if (response.ok || response.status === httpStatusMethodNotAllowed) {
      return;
    }

    if (response.status === 404 && attempt === 0) {
      await new Promise((resolve) => setTimeout(resolve, 800));
      continue;
    }

    const text = await response.text();
    const body = parseResponseTextBody(text);
    throw new ApiError(response.status, body || `Request failed with status ${response.status}`);
  }
};

const parseResponseTextBody = (text: string): unknown => {
  if (!text) {
    return text;
  }

  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
};

export const getAdminUIInventory = async (
  signal?: AbortSignal,
): Promise<AdminUIInventoryItem[]> => {
  return (await request('/admin-uis', { method: 'GET', signal })) || [];
};

export const getDatabaseInventory = async (
  signal?: AbortSignal,
): Promise<DatabaseInventoryItem[]> => {
  return (await request('/databases', { method: 'GET', signal })) || [];
};

export const getQueueInventory = async (signal?: AbortSignal): Promise<QueueInventoryItem[]> => {
  return (await request('/queues', { method: 'GET', signal })) || [];
};

export const getServiceInventory = async (
  signal?: AbortSignal,
): Promise<ServiceInventoryItem[]> => {
  return (await request('/services', { method: 'GET', signal })) || [];
};

export const getDiscoveryDiagnostics = async (
  signal?: AbortSignal,
): Promise<DiscoveryDiagnostics> => {
  return (await request('/discovery/diagnostics', {
    method: 'GET',
    signal,
  })) as DiscoveryDiagnostics;
};

export const getOperationalStatus = async (signal?: AbortSignal): Promise<OperationalStatus> => {
  return (await request('/operational/status', {
    method: 'GET',
    signal,
  })) as OperationalStatus;
};

export const buildRealtimeEventsURL = (): string => apiUrl('/events');

export const getPermissions = async (signal?: AbortSignal): Promise<AuthPermissions> => {
  return (await request<AuthPermissions>('/me/permissions', {
    method: 'GET',
    signal,
  })) as AuthPermissions;
};

export const launchMySQLConsole = async (
  environment: string,
  signal?: AbortSignal,
): Promise<MySQLConsoleLaunchResponse> => {
  return (await request(`/admin/mysql/console/${encodeURIComponent(environment)}/launch`, {
    method: 'POST',
    signal,
  })) as MySQLConsoleLaunchResponse;
};

export const launchMongoDBConsole = async (
  environment: string,
  signal?: AbortSignal,
): Promise<MongoDBConsoleLaunchResponse> => {
  return (await request(`/admin/mongodb/console/${encodeURIComponent(environment)}/launch`, {
    method: 'POST',
    signal,
  })) as MongoDBConsoleLaunchResponse;
};

export const launchRabbitMQConsole = async (
  environment: string,
  signal?: AbortSignal,
): Promise<RabbitMQConsoleLaunchResponse> => {
  return (await request(`/admin/rabbitmq/console/${encodeURIComponent(environment)}/launch`, {
    method: 'POST',
    signal,
  })) as RabbitMQConsoleLaunchResponse;
};

export const launchRedisConsole = async (
  environment: string,
  signal?: AbortSignal,
): Promise<RedisConsoleLaunchResponse> => {
  return (await request(`/admin/redis/console/${encodeURIComponent(environment)}/launch`, {
    method: 'POST',
    signal,
  })) as RedisConsoleLaunchResponse;
};

export const launchPostgreSQLConsole = async (
  environment: string,
  signal?: AbortSignal,
): Promise<PostgreSQLConsoleLaunchResponse> => {
  return (await request(`/admin/postgresql/console/${encodeURIComponent(environment)}/launch`, {
    method: 'POST',
    signal,
  })) as PostgreSQLConsoleLaunchResponse;
};
