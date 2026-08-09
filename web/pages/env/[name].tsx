import Link from 'next/link';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useRouter } from 'next/router';
import { PlatformShell } from '../../components/PlatformShell';
import { ProtectedRoute } from '../../components/ProtectedRoute';
import { AccessDenied } from '../../components/AccessDenied';
import { ErrorBanner } from '../../components/ErrorBanner';
import { EnvironmentDetailsSkeleton } from '../../components/LoadingSkeleton';
import { PermissionGuard } from '../../components/PermissionGuard';
import { useAuth } from '../../lib/auth';
import {
  dedupe,
  getServiceEndpointCandidates,
  getServicePortEndpoints,
  toEnvironmentToolKind,
} from '../../lib/endpointDiscovery';
import {
  useEnvironment,
  useEnvironmentAdminUIs,
  useEnvironmentHealth,
  useEnvironmentPods,
  useEnvironmentServices,
  useProxyRoutes,
} from '../../lib/environmentHooks';
import {
  ApiError,
  buildLogsWebSocketURL,
  checkLogsWebSocketStream,
  checkProxyRoute,
  isApiError,
  launchMySQLConsole,
  launchMongoDBConsole,
  launchRabbitMQConsole,
  launchRedisConsole,
  launchPostgreSQLConsole,
} from '../../lib/api';
import {
  openLaunchedConsole,
  type ConsoleLauncher,
  type LaunchStatus,
} from '../../lib/consoleUtils';
import {
  logStreamStatusMessage,
  hasExhaustedReconnects,
  reconnectDelayForAttempt,
  shouldReconnectLogStream,
} from '../../lib/logStreamCore.mjs';
import { toolRouteEmptyMessage } from '../../lib/toolAvailability.mjs';
import type {
  ApiEnvironment,
  ApiService,
  EnvironmentHealth,
  EnvironmentHealthStatus,
  EnvironmentToolAction,
  LogStreamMessage,
  PodSummary,
  ProxyRoutes,
  ServiceEndpoint,
} from '../../types/environment';

const normalizeMap = (value?: Record<string, string>) => value || {};

const toolDefinitions: Record<EnvironmentToolAction, { name: string; description: string }> = {
  mysql: {
    name: 'MySQL',
    description: 'Open database console for MySQL namespace service',
  },
  mongodb: {
    name: 'MongoDB',
    description: 'Open database console for MongoDB namespace service',
  },
  rabbitmq: {
    name: 'RabbitMQ',
    description: 'Open management dashboard for RabbitMQ namespace service',
  },
  redis: {
    name: 'Redis',
    description: 'Open Redis Commander for Redis namespace service',
  },
  postgresql: {
    name: 'PostgreSQL',
    description: 'Open pgweb database console for PostgreSQL namespace service',
  },
  memcached: {
    name: 'Memcached',
    description: 'View live Memcached stats for namespace service',
  },
  'admin-ui': {
    name: 'Admin UI',
    description: 'Open integrated admin UI via platform gateway',
  },
  logs: {
    name: 'Logs',
    description: 'Stream live Kubernetes pod logs',
  },
};

const statusClasses = {
  healthy: 'border border-status-ok bg-status-ok-dim/50 text-status-ok',
  degraded: 'border border-status-warning bg-status-warning-dim/50 text-status-warning',
  failed: 'border border-status-error bg-status-error-dim/50 text-status-error',
  terminating: 'border border-surface-border bg-surface-input text-content-secondary',
} as const;

const statusLabel: Record<EnvironmentHealthStatus, string> = {
  healthy: 'Healthy',
  degraded: 'Degraded',
  failed: 'Failed',
  terminating: 'Terminating',
};

function formatCreatedAt(value?: string): string {
  if (!value) {
    return 'unknown';
  }

  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString();
}

function openInNewTab(url: string) {
  window.open(url, '_blank', 'noopener,noreferrer');
}

function sortRoutesByService(a: ApiService, b: ApiService): number {
  if (a.name === b.name) {
    return a.namespace.localeCompare(b.namespace);
  }
  return a.name.localeCompare(b.name);
}

type RouteBackedTool = {
  kind: EnvironmentToolAction;
  service: ApiService;
  port: number;
  scheme: string;
  route: string;
  status: 'available';
};

function selectRoutePort(tool: string, service: ApiService): number {
  const preferred =
    tool === 'mysql' ? [80, 443] : tool === 'mongodb' ? [8081] : tool === 'rabbitmq' ? [15672] : [];
  for (const wanted of preferred) {
    const match = service.ports.find(
      (port) => port.port === wanted && port.protocol.toUpperCase() === 'TCP',
    );
    if (match) {
      return match.port;
    }
  }
  return (
    service.ports.find((port) => port.protocol.toUpperCase() === 'TCP')?.port ||
    service.ports[0]?.port ||
    0
  );
}

function routeScheme(port: number): string {
  return port === 443 || port === 8443 ? 'https' : 'http';
}

function toolRoutePath(tool: string, environmentName: string): string {
  // All tools (including rabbitmq) use /proxy/{tool}/{env} so that
  // checkProxyRoute's apiUrl() call resolves to /api/proxy/{tool}/{env},
  // which IS a registered Go gateway route (/api/proxy/*).
  // The top-level /rabbitmq/* route still works for direct bookmarks.
  return `/proxy/${tool}/${encodeURIComponent(environmentName)}`;
}

function routeTargetLabel(route: RouteBackedTool): string {
  return `${route.service.name}:${route.port}`;
}

function isAdminUIRouteService(tool: string, service: ApiService): boolean {
  const labels = service.labels || {};
  if (tool === 'mysql') {
    return service.name === 'phpmyadmin' || labels['app.kubernetes.io/name'] === 'phpmyadmin';
  }
  if (tool === 'mongodb') {
    return (
      service.name === 'mongo-express' ||
      labels.app === 'mongo-express' ||
      labels['app.kubernetes.io/name'] === 'mongo-express'
    );
  }
  if (tool === 'rabbitmq') {
    return (
      service.name === 'rabbitmq' &&
      service.ports.some((port) => port.port === 15672 || port.name === 'http-stats')
    );
  }
  return false;
}

function adminUIDisplayName(route: RouteBackedTool): string {
  if (route.kind === 'mysql') {
    return 'phpMyAdmin';
  }
  if (route.kind === 'mongodb') {
    return 'Mongo Express';
  }
  if (route.kind === 'rabbitmq') {
    return 'RabbitMQ Management';
  }
  return route.service.name;
}

function consoleConfigName(kind: EnvironmentToolAction): string {
  if (kind === 'mysql') {
    return 'mysql_console';
  }
  if (kind === 'redis') {
    return 'redis_console';
  }
  if (kind === 'postgresql') {
    return 'postgresql_console';
  }
  return `${kind} console`;
}

const postgresqlConsoleLaunchTimeoutMs = 60_000;
const postgresqlConsoleLaunchTimeoutMessage =
  'PostgreSQL console did not become ready within 60s. Check pgweb pod status.';

function apiErrorText(value: unknown, key: 'error' | 'hint'): string {
  if (!value) {
    return '';
  }
  if (typeof value === 'object' && value !== null && key in value) {
    const nested = (value as Record<string, unknown>)[key];
    if (typeof nested === 'string') {
      return nested;
    }
  }
  return '';
}

function serviceLaunchErrorMessage(error: unknown, toolKind: EnvironmentToolAction): string {
  if (isApiError(error)) {
    if (error.status === 401) {
      return 'Your session expired. Sign in again before opening this tool.';
    }
    if (error.status === 403) {
      const consoleName = toolKind === 'redis' ? 'Redis Console' : 'PostgreSQL Console';
      return `Insufficient permissions to launch ${consoleName}.`;
    }
    if (error.status === 404) {
      if (toolKind === 'redis') {
        return 'No Redis service found for this environment.';
      }
      if (toolKind === 'postgresql') {
        return 'No PostgreSQL service found for this environment.';
      }
      return 'No discovered service found for this environment.';
    }
    if (error.status === 424) {
      const message = apiErrorText(error.body, 'error');
      const hint = apiErrorText(error.body, 'hint');
      if (message && hint) {
        if (toolKind === 'mysql') {
          return `Cannot open MySQL: ${message}. Hint: ${hint}`;
        }
        return `${message}. Hint: ${hint}`;
      }
      if (toolKind === 'mysql') {
        return 'MySQL credentials are not configured for this environment.';
      }
      return 'Credentials are not available for this tool - check the secret configuration.';
    }
    if (error.status === 503) {
      const consoleName =
        toolKind === 'redis' ? 'Redis' : toolKind === 'postgresql' ? 'PostgreSQL' : 'Service';
      return `${consoleName} Console is unavailable — check ${consoleConfigName(toolKind)} config.`;
    }
  }

  return error instanceof Error ? error.message : 'Unable to open this tool.';
}

function proxyLaunchErrorMessage(error: unknown, toolKind: EnvironmentToolAction): string {
  const parseProxyErrorBody = (value: unknown): string => {
    if (!value) {
      return '';
    }
    if (typeof value === 'string') {
      return value;
    }
    if (typeof value === 'object' && value !== null && 'error' in value) {
      const nested = (value as { error?: unknown }).error;
      if (typeof nested === 'string') {
        return nested;
      }
    }
    return '';
  };

  if (isApiError(error)) {
    if (error.status === 401) {
      return 'Your session expired. Sign in again before opening this tool.';
    }
    if (error.status === 403) {
      return 'You do not have access to this tool or environment.';
    }
    if (error.status === 404) {
      if (
        toolKind === 'postgresql' &&
        parseProxyErrorBody(error.body).toLowerCase().includes('session')
      ) {
        return 'PostgreSQL console not launched yet — click Launch to start it.';
      }
      return 'No discovered route exists for this tool in this environment.';
    }
    if (error.status === 424) {
      return 'Credentials are not available for this tool - check the secret configuration.';
    }
    if (error.status === 502 || error.status === 503) {
      return 'The route exists, but the upstream service is unavailable.';
    }
  }

  return error instanceof Error ? error.message : 'Unable to open this tool.';
}

function EndpointList({ endpoints }: { endpoints: ServiceEndpoint[] }) {
  return (
    <div className="flex flex-wrap gap-2">
      {endpoints.length === 0 ? (
        <span className="text-content-muted">No endpoint available</span>
      ) : (
        endpoints.map((item) => {
          const href = /^https?:\/\//.test(item.value) ? item.value : `https://${item.value}`;

          return (
            <a
              href={href}
              key={`${item.label}-${item.value}`}
              target="_blank"
              rel="noreferrer noopener"
              className="rounded border border-surface-border bg-surface-input px-2 py-1 text-xs text-content-secondary hover:border-brand hover:text-brand-text"
              title={item.label}
            >
              {item.value}
            </a>
          );
        })
      )}
    </div>
  );
}

function MetadataList({
  entries,
  emptyText,
  testId,
}: {
  entries: [string, string][];
  emptyText: string;
  testId: string;
}) {
  if (entries.length === 0) {
    return <p className="text-sm text-content-muted">{emptyText}</p>;
  }

  return (
    <dl
      className="grid grid-cols-1 gap-x-4 gap-y-2 text-sm sm:grid-cols-[minmax(220px,40%)_minmax(0,1fr)]"
      data-testid={testId}
    >
      {entries.map(([key, value]) => (
        <div key={key} className="contents">
          <dt className="min-w-0 font-mono text-xs leading-5 text-content-secondary [overflow-wrap:anywhere]">
            {key}
          </dt>
          <dd className="min-w-0 leading-5 text-content-primary [overflow-wrap:anywhere]">
            {value}
          </dd>
        </div>
      ))}
    </dl>
  );
}

function HealthComponentGrid({ health }: { health?: EnvironmentHealth }) {
  const entries = Object.entries(health?.components || {});

  if (!health || entries.length === 0) {
    return (
      <p className="mt-3 text-sm text-content-secondary">No health telemetry available yet.</p>
    );
  }

  return (
    <div className="mt-4 grid gap-3 md:grid-cols-4">
      {entries.map(([name, component]) => (
        <div key={name} className="rounded-card border border-surface-border bg-surface p-3">
          <p className="text-xs uppercase tracking-[0.16em] text-content-muted">{name}</p>
          <p className="mt-2 text-lg font-semibold text-content-primary">
            {component.ready}/{component.total}
          </p>
          {component.warnings?.length ? (
            <p
              className="mt-1 truncate text-xs text-status-warning"
              title={component.warnings.join('; ')}
            >
              {component.warnings[0]}
            </p>
          ) : (
            <p className="mt-1 text-xs text-content-muted">Ready</p>
          )}
        </div>
      ))}
    </div>
  );
}

function LogsViewer({ environmentName, canRead }: { environmentName: string; canRead: boolean }) {
  const podsQuery = useEnvironmentPods(canRead ? environmentName || undefined : undefined);
  const pods = useMemo(() => (podsQuery.data as PodSummary[]) ?? [], [podsQuery.data]);
  const [selectedPod, setSelectedPod] = useState('');
  const [selectedContainer, setSelectedContainer] = useState('');
  const [tailLines, setTailLines] = useState(200);
  const [lines, setLines] = useState<LogStreamMessage[]>([]);
  const [streaming, setStreaming] = useState(false);
  const [streamError, setStreamError] = useState<string | null>(null);
  const reconnectAttemptRef = useRef(0);

  const selectedPodSummary = useMemo(
    () => pods.find((pod) => pod.name === selectedPod),
    [pods, selectedPod],
  );

  useEffect(() => {
    if (!selectedPod && pods.length > 0) {
      setSelectedPod(pods[0].name);
    }
  }, [pods, selectedPod]);

  useEffect(() => {
    const containers = selectedPodSummary?.containers || [];
    if (
      containers.length > 0 &&
      !containers.some((container) => container.name === selectedContainer)
    ) {
      setSelectedContainer(containers[0].name);
    }
  }, [selectedContainer, selectedPodSummary]);

  useEffect(() => {
    if (!streaming || !canRead || !environmentName || !selectedPod || !selectedContainer) {
      return undefined;
    }

    let intentionalClose = false;
    let socket: WebSocket | null = null;
    let reconnectTimer: ReturnType<typeof setTimeout> | undefined;
    const abortController = new AbortController();
    setStreamError(null);

    const scheduleReconnect = () => {
      if (hasExhaustedReconnects(reconnectAttemptRef.current)) {
        setStreamError('Log stream failed after several attempts. Click Retry to try again.');
        setStreaming(false);
        return;
      }
      const delay = reconnectDelayForAttempt(reconnectAttemptRef.current);
      reconnectAttemptRef.current += 1;
      setStreamError(`Log stream disconnected; reconnecting in ${Math.round(delay / 1000)}s...`);
      reconnectTimer = setTimeout(connect, delay);
    };

    const connect = () => {
      if (intentionalClose || abortController.signal.aborted) {
        return;
      }

      checkLogsWebSocketStream(
        environmentName,
        selectedPod,
        selectedContainer,
        tailLines,
        abortController.signal,
      )
        .then(() => {
          if (intentionalClose || abortController.signal.aborted) {
            return;
          }
          socket = new WebSocket(
            buildLogsWebSocketURL(environmentName, selectedPod, selectedContainer, tailLines),
          );

          socket.onopen = () => {
            reconnectAttemptRef.current = 0;
            setStreamError(null);
          };

          socket.onmessage = (event) => {
            try {
              const message = JSON.parse(event.data) as LogStreamMessage;
              setLines((current) => [...current.slice(-1999), message]);
              if (message.type === 'error') {
                setStreamError(message.message || 'Log stream error');
              }
            } catch {
              setLines((current) => [
                ...current.slice(-1999),
                {
                  type: 'line',
                  line: String(event.data),
                  pod: selectedPod,
                  container: selectedContainer,
                },
              ]);
            }
          };
          socket.onerror = () => {
            setStreamError('Log websocket connection failed');
          };
          socket.onclose = (event) => {
            socket = null;
            if (shouldReconnectLogStream({ intentionalClose, status: 0, code: event.code })) {
              scheduleReconnect();
              return;
            }
            if (!intentionalClose) {
              setStreaming(false);
            }
          };
        })
        .catch((error) => {
          if (intentionalClose || abortController.signal.aborted) {
            return;
          }
          if (error instanceof ApiError) {
            setStreamError(logStreamStatusMessage(error.status));
            if (!shouldReconnectLogStream({ intentionalClose, status: error.status, code: 1006 })) {
              setStreaming(false);
              return;
            }
          } else {
            setStreamError(error instanceof Error ? error.message : 'Log stream probe failed');
          }
          scheduleReconnect();
        });
    };

    connect();

    return () => {
      intentionalClose = true;
      abortController.abort();
      if (reconnectTimer) {
        clearTimeout(reconnectTimer);
      }
      socket?.close(1000, 'stopped');
      socket = null;
    };
  }, [canRead, environmentName, selectedContainer, selectedPod, streaming, tailLines]);

  useEffect(() => {
    if (!streaming) {
      reconnectAttemptRef.current = 0;
    }
  }, [streaming]);

  const canStart = canRead && selectedPod && selectedContainer;

  return (
    <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
      <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div>
          <h2 className="text-lg font-medium">Pod logs</h2>
          <p className="mt-1 text-sm text-content-secondary">
            Live namespace-scoped Kubernetes logs with pod and container selection.
          </p>
        </div>
        <button
          type="button"
          // Stop must always be clickable when streaming — even if canStart
          // transiently becomes false (e.g. during pod-selector reset).
          // Start is disabled when there is no valid pod/container selected.
          disabled={streaming ? false : !canStart}
          onClick={() => {
            if (streaming) {
              setStreamError(null);
              reconnectAttemptRef.current = 0;
              setStreaming(false);
              return;
            }
            reconnectAttemptRef.current = 0;
            setLines([]);
            setStreaming(true);
          }}
          className={`rounded border px-3 py-2 text-sm ${
            streaming
              ? 'border-yellow-500 bg-yellow-950 text-yellow-100'
              : !canStart
                ? 'cursor-not-allowed border-slate-700 bg-slate-800 text-slate-500'
                : 'border-indigo-500 bg-indigo-950 text-indigo-100'
          }`}
        >
          {streaming ? 'Stop stream' : 'Start stream'}
        </button>
      </div>

      {!canRead ? (
        <p className="mt-3 rounded border border-amber-700 bg-amber-950/30 px-3 py-2 text-sm text-amber-200">
          Access restricted: pod logs require admin role.
        </p>
      ) : null}

      {podsQuery.isError ? (
        isApiError(podsQuery.error) && podsQuery.error.status === 403 ? (
          <p className="mt-3 rounded border border-amber-700 bg-amber-950/30 px-3 py-2 text-sm text-amber-200">
            Access restricted: pod logs unavailable — either your role does not permit log access or
            the gateway service account lacks Kubernetes RBAC permissions for pods in this
            namespace.
          </p>
        ) : (
          <p className="mt-3 rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
            Failed to load pods:{' '}
            {podsQuery.error instanceof Error ? podsQuery.error.message : 'Unknown error'}
          </p>
        )
      ) : null}

      <div className="mt-4 grid gap-3 md:grid-cols-[1fr_1fr_120px]">
        <label className="text-sm text-slate-300">
          Pod
          <select
            value={selectedPod}
            onChange={(event) => {
              setSelectedPod(event.target.value);
              setSelectedContainer('');
              setStreamError(null);
              reconnectAttemptRef.current = 0;
              setStreaming(false);
            }}
            className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100"
          >
            {pods.length === 0 ? <option value="">No pods</option> : null}
            {pods.map((pod) => (
              <option key={pod.name} value={pod.name}>
                {pod.name} ({pod.phase})
              </option>
            ))}
          </select>
        </label>
        <label className="text-sm text-slate-300">
          Container
          <select
            value={selectedContainer}
            onChange={(event) => {
              setSelectedContainer(event.target.value);
              setStreamError(null);
              reconnectAttemptRef.current = 0;
              setStreaming(false);
            }}
            className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100"
          >
            {(selectedPodSummary?.containers || []).map((container) => (
              <option key={container.name} value={container.name}>
                {container.name}
                {container.ready ? '' : ' (not ready)'}
              </option>
            ))}
          </select>
        </label>
        <label className="text-sm text-slate-300">
          Tail
          <input
            type="number"
            min={10}
            max={5000}
            value={tailLines}
            onChange={(event) => setTailLines(Number(event.target.value || 200))}
            className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100"
          />
        </label>
      </div>

      {streamError ? (
        <div className="mt-3 flex items-center justify-between gap-3 rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
          <span>{streamError}</span>
          {!streaming && hasExhaustedReconnects(reconnectAttemptRef.current) ? (
            <button
              type="button"
              onClick={() => {
                reconnectAttemptRef.current = 0;
                setStreamError(null);
                setStreaming(true);
              }}
              className="rounded border border-red-500 bg-red-950 px-2 py-1 text-xs text-red-100 hover:bg-red-900"
            >
              Retry
            </button>
          ) : null}
        </div>
      ) : null}

      <div className="mt-4 h-96 overflow-auto rounded border border-slate-800 bg-black p-3 font-mono text-xs text-slate-200">
        {lines.length === 0 ? (
          <p className="text-slate-500">
            {streaming ? 'Waiting for log lines…' : 'Start stream to view logs.'}
          </p>
        ) : (
          lines.map((entry, index) => (
            <div
              key={`${entry.pod}-${entry.container}-${index}`}
              className={entry.type === 'error' ? 'text-red-300' : 'text-slate-200'}
            >
              <span className="text-slate-500">
                {entry.pod || selectedPod}/{entry.container || selectedContainer}
              </span>{' '}
              {entry.line || entry.message}
            </div>
          ))
        )}
      </div>
    </section>
  );
}

export default function EnvironmentDetailsPage() {
  const router = useRouter();
  const environmentName = typeof router.query.name === 'string' ? String(router.query.name) : '';

  const environmentQuery = useEnvironment(environmentName || undefined);
  const servicesQuery = useEnvironmentServices(environmentName || undefined);
  const proxyRoutesQuery = useProxyRoutes();
  const adminUIsQuery = useEnvironmentAdminUIs(environmentName || undefined);
  const healthQuery = useEnvironmentHealth(environmentName || undefined);
  const { canReadEnvironment, canUseTool, permissionsLoading, isLoading: authLoading } = useAuth();
  const [launchError, setLaunchError] = useState<string | null>(null);
  const [checkingRoute, setCheckingRoute] = useState('');
  const [launchStatus, setLaunchStatus] = useState<LaunchStatus>(null);
  const [openReadyUrl, setOpenReadyUrl] = useState<string | null>(null);

  const environment = environmentQuery.data as ApiEnvironment | undefined;
  const services = useMemo(() => servicesQuery.data || [], [servicesQuery.data]);
  const proxyRoutes = useMemo(
    () => proxyRoutesQuery.data || ({} as ProxyRoutes),
    [proxyRoutesQuery.data],
  );
  const health = healthQuery.data;
  const canAccessEnvironment = environment ? canReadEnvironment(environment.labels) : false;

  useEffect(() => {
    setLaunchError(null);
    setCheckingRoute('');
    setLaunchStatus(null);
    setOpenReadyUrl(null);
  }, [environmentName]);

  const openConsoleWithFallback = async (
    launcher: ConsoleLauncher,
    targetEnvironmentName: string,
    options: {
      timeoutMs?: number;
      timeoutMessage?: string;
      statusKey?: string;
      onStatus?: (status: LaunchStatus) => void;
    },
  ) => {
    const result = await openLaunchedConsole(launcher, targetEnvironmentName, options);
    if (!result.openedInTab) {
      setOpenReadyUrl(result.url);
    }
  };

  const currentProxyRoutes = useMemo(() => {
    if (!environmentName) {
      return {};
    }
    return proxyRoutes[environmentName] || {};
  }, [environmentName, proxyRoutes]);

  const environmentNotFound =
    isApiError(environmentQuery.error) && environmentQuery.error.status === 404;
  const environmentForbidden =
    isApiError(environmentQuery.error) && environmentQuery.error.status === 403;
  const environmentLoadError =
    environmentQuery.isError && !environmentNotFound && !environmentForbidden;
  const notFound = Boolean(environmentName) && environmentNotFound;

  const status = health?.status || 'degraded';

  const routeBackedTools = useMemo<RouteBackedTool[]>(() => {
    if (!environmentName) {
      return [];
    }

    return (['mysql', 'mongodb', 'rabbitmq', 'redis', 'postgresql'] as const).flatMap((kind) => {
      if (!canUseTool(kind, 'read')) {
        return [];
      }

      return (currentProxyRoutes[kind] || [])
        .slice()
        .sort(sortRoutesByService)
        .map((service) => {
          const port = selectRoutePort(kind, service);
          return {
            kind,
            service,
            port,
            scheme: routeScheme(port),
            route: toolRoutePath(kind, environmentName),
            status: 'available' as const,
          };
        });
    });
  }, [canUseTool, currentProxyRoutes, environmentName]);

  const availableToolKinds = useMemo(
    () => dedupe(routeBackedTools.map((route) => route.kind)),
    [routeBackedTools],
  );

  const serviceBackedConsoles = useMemo(
    () =>
      (['mysql', 'mongodb', 'redis', 'postgresql', 'memcached'] as const).filter(
        (kind) => canUseTool(kind, 'launch') && services.some((service) => service.kind === kind),
      ),
    [canUseTool, services],
  );

  const visibleRouteTools = useMemo(
    () => (['rabbitmq'] as const).filter((kind) => canUseTool(kind, 'read')),
    [canUseTool],
  );

  const allowedToolsWithoutRoutes = useMemo(
    () => visibleRouteTools.filter((kind) => !currentProxyRoutes[kind]?.length),
    [currentProxyRoutes, visibleRouteTools],
  );

  const adminUIRoutes = useMemo(
    () => routeBackedTools.filter((route) => isAdminUIRouteService(route.kind, route.service)),
    [routeBackedTools],
  );

  const onDemandAdminConsoleTools = useMemo(
    () =>
      serviceBackedConsoles.filter(
        (kind) =>
          kind === 'mysql' || kind === 'mongodb' || kind === 'redis' || kind === 'postgresql',
      ),
    [serviceBackedConsoles],
  );

  const hasAdminUICards = adminUIRoutes.length > 0 || onDemandAdminConsoleTools.length > 0;

  const labelEntries = useMemo(
    () => Object.entries(normalizeMap(environment?.labels)).sort(([a], [b]) => a.localeCompare(b)),
    [environment?.labels],
  );

  const annotationEntries = useMemo(
    () =>
      Object.entries(normalizeMap(environment?.annotations)).sort(([a], [b]) => a.localeCompare(b)),
    [environment?.annotations],
  );

  const loading = environmentQuery.isLoading || authLoading || permissionsLoading;
  const detailsLoading =
    Boolean(environment) &&
    (servicesQuery.isLoading || proxyRoutesQuery.isLoading || healthQuery.isLoading);
  const canRenderDetails =
    Boolean(environment) &&
    canAccessEnvironment &&
    !notFound &&
    !environmentLoadError &&
    !environmentForbidden;

  return (
    <ProtectedRoute>
      <PlatformShell
        title={environmentName || 'Unknown environment'}
        eyebrow="Environment details"
        description={`Namespace: ${environmentName || '-'}`}
        actions={
          <Link
            href="/environments"
            className="rounded border border-slate-700 px-3 py-2 text-xs text-slate-200 hover:bg-slate-800"
          >
            Back to environments
          </Link>
        }
      >
        {loading ? <EnvironmentDetailsSkeleton /> : null}

        {!loading && detailsLoading ? (
          <p className="rounded border border-slate-700 bg-slate-900/80 px-4 py-3">
            Loading environment details…
          </p>
        ) : null}

        {!loading && environmentLoadError ? (
          <ErrorBanner
            title="Failed to load environment"
            message={
              <>
                <span>
                  {environmentQuery.error instanceof Error
                    ? environmentQuery.error.message
                    : 'Unknown error'}
                </span>
                {environmentQuery.failureCount > 0 ? (
                  <span className="ml-2 text-red-300">
                    Attempts: {environmentQuery.failureCount}
                  </span>
                ) : null}
              </>
            }
            action={{ label: 'Retry', onClick: () => void environmentQuery.refetch() }}
          />
        ) : null}

        {!loading && environmentForbidden ? (
          <AccessDenied
            title="Access denied"
            message="You do not have permission to view this environment."
          />
        ) : null}

        {servicesQuery.isError ? (
          isApiError(servicesQuery.error) && servicesQuery.error.status === 403 ? (
            <AccessDenied
              title="Access denied"
              message="You do not have permission to read this environment."
            />
          ) : (
            <p className="rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
              Failed to load services:{' '}
              {servicesQuery.error instanceof Error ? servicesQuery.error.message : 'Unknown error'}
            </p>
          )
        ) : null}

        {healthQuery.isError ? (
          isApiError(healthQuery.error) && healthQuery.error.status === 403 ? (
            <AccessDenied
              title="Access denied"
              message="You do not have permission to read health for this environment."
            />
          ) : (
            <p className="rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
              Failed to load health:{' '}
              {healthQuery.error instanceof Error ? healthQuery.error.message : 'Unknown error'}
            </p>
          )
        ) : null}

        {!loading && Boolean(environmentName) && environment && !canAccessEnvironment ? (
          <AccessDenied
            title="Access denied"
            message="You do not have permission to view this environment."
          />
        ) : null}

        {!loading && notFound ? (
          <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
            <h2 className="text-lg font-medium">Environment not found</h2>
            <p className="mt-2 text-content-secondary">
              Environment <span className="font-semibold">{environmentName}</span> does not exist or
              is no longer available.
            </p>
            <Link
              href="/environments"
              className="mt-4 inline-flex rounded border border-surface-border px-3 py-2 text-sm text-content-primary hover:bg-surface-hover"
            >
              Back to environments
            </Link>
          </section>
        ) : null}

        {canRenderDetails ? (
          <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
            <h2 className="text-lg font-medium">Status</h2>
            <div className="flex flex-wrap items-center justify-between gap-3 pt-2">
              <p
                className={`inline-flex rounded border px-2 py-1 text-xs ${statusClasses[status]}`}
              >
                {statusLabel[status]}
              </p>
              <p className="text-sm text-content-secondary">
                Created: {formatCreatedAt(environment.createdAt)}
              </p>
            </div>
            <p className="mt-3 text-sm text-content-secondary">
              {health?.message || 'Health aggregation is warming up.'}
            </p>
            <HealthComponentGrid health={health} />
          </section>
        ) : null}

        {canRenderDetails ? (
          <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
            <h2 className="text-lg font-medium">Metadata</h2>
            <div className="mt-3 grid gap-6 md:grid-cols-2">
              <div>
                <p className="mb-2 text-xs uppercase tracking-[0.2em] text-content-secondary">
                  Labels
                </p>
                <div className="rounded border border-surface-border bg-surface p-3">
                  <MetadataList
                    entries={labelEntries}
                    emptyText="No labels discovered"
                    testId="metadata-labels"
                  />
                </div>
              </div>
              <div>
                <p className="mb-2 text-xs uppercase tracking-[0.2em] text-content-secondary">
                  Annotations
                </p>
                <div className="rounded border border-surface-border bg-surface p-3">
                  <MetadataList
                    entries={annotationEntries}
                    emptyText="No annotations discovered"
                    testId="metadata-annotations"
                  />
                </div>
              </div>
            </div>
          </section>
        ) : null}

        {canRenderDetails ? (
          <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
            <h2 className="text-lg font-medium">Available tools</h2>
            <p className="mt-1 text-sm text-content-secondary">
              Detected services in this environment namespace.
            </p>

            {availableToolKinds.length === 0 && serviceBackedConsoles.length === 0 ? (
              <p className="mt-4 text-sm text-slate-500">
                No admin tools discovered for this environment.
              </p>
            ) : null}

            {allowedToolsWithoutRoutes.length > 0 ? (
              <div className="mt-4 rounded border border-amber-700/70 bg-amber-950/30 px-3 py-2 text-sm text-amber-200">
                <p>{toolRouteEmptyMessage({ allowedByRbac: true, routeDiscovered: false })}</p>
                <p className="mt-1 text-xs text-amber-100/80">
                  Missing routes:{' '}
                  {allowedToolsWithoutRoutes.map((kind) => toolDefinitions[kind].name).join(', ')}
                </p>
              </div>
            ) : null}

            {launchError ? (
              <p className="mt-4 rounded border border-red-700 bg-red-950/40 px-3 py-2 text-sm text-red-200">
                {launchError}
              </p>
            ) : null}

            {launchStatus ? (
              <div className="mt-4 flex items-center gap-3 rounded border border-indigo-700/70 bg-indigo-950/30 px-3 py-2 text-sm text-indigo-100">
                <span className="h-3 w-3 animate-spin rounded-full border-2 border-indigo-200 border-t-transparent" />
                <span>{launchStatus.message}</span>
              </div>
            ) : null}

            {openReadyUrl ? (
              <div className="mt-4 rounded border border-emerald-700/70 bg-emerald-950/30 px-3 py-2 text-sm text-emerald-200">
                Console is ready.{' '}
                <a
                  href={openReadyUrl}
                  target="_blank"
                  rel="noreferrer noopener"
                  className="underline"
                  onClick={() => setOpenReadyUrl(null)}
                >
                  Open admin panel
                </a>
              </div>
            ) : null}

            <div className="mt-6 flex flex-wrap gap-3">
              {availableToolKinds.map((kind) => {
                const config = toolDefinitions[kind];
                const route = routeBackedTools.find((item) => item.kind === kind);
                const canLaunch =
                  canReadEnvironment(environment?.labels || {}) && canUseTool(kind, 'launch');

                const handleClick = async () => {
                  if (!route) {
                    return;
                  }

                  setLaunchError(null);
                  setLaunchStatus(null);
                  setOpenReadyUrl(null);
                  setCheckingRoute(route.route);
                  try {
                    if (kind === 'mysql') {
                      await openConsoleWithFallback(launchMySQLConsole, environmentName, {
                        statusKey: route.route,
                        onStatus: setLaunchStatus,
                      });
                    } else if (kind === 'mongodb') {
                      await openConsoleWithFallback(launchMongoDBConsole, environmentName, {
                        statusKey: route.route,
                        onStatus: setLaunchStatus,
                      });
                    } else if (kind === 'rabbitmq') {
                      await openConsoleWithFallback(launchRabbitMQConsole, environmentName, {
                        statusKey: route.route,
                        onStatus: setLaunchStatus,
                      });
                    } else if (kind === 'redis') {
                      await openConsoleWithFallback(launchRedisConsole, environmentName, {
                        statusKey: route.route,
                        onStatus: setLaunchStatus,
                      });
                    } else if (kind === 'postgresql') {
                      await openConsoleWithFallback(launchPostgreSQLConsole, environmentName, {
                        timeoutMs: postgresqlConsoleLaunchTimeoutMs,
                        timeoutMessage: postgresqlConsoleLaunchTimeoutMessage,
                        statusKey: route.route,
                        onStatus: setLaunchStatus,
                      });
                    } else {
                      await checkProxyRoute(route.route);
                      openInNewTab(route.route);
                    }
                  } catch (error) {
                    setLaunchError(proxyLaunchErrorMessage(error, route.kind));
                  } finally {
                    setCheckingRoute('');
                    setLaunchStatus(null);
                  }
                };

                return (
                  <button
                    key={kind}
                    type="button"
                    onClick={canLaunch ? handleClick : undefined}
                    disabled={!canLaunch || checkingRoute === route?.route}
                    className={`rounded border px-3 py-2 text-sm ${canLaunch ? 'border-indigo-500 bg-indigo-950 text-indigo-100' : 'cursor-not-allowed border-slate-700 bg-slate-900 text-slate-500'}`}
                    title={
                      !canLaunch
                        ? 'You do not have access to this tool for this environment'
                        : `${config.description}; route ${route?.route || ''}`
                    }
                  >
                    {checkingRoute === route?.route
                      ? `Launching ${config.name}…`
                      : `Open ${config.name}`}
                  </button>
                );
              })}

              {/* On-demand tools detected from service list, not proxy routes */}
              {serviceBackedConsoles
                .filter((kind) => !availableToolKinds.includes(kind))
                .map((kind) => {
                  const config = toolDefinitions[kind];
                  const canLaunch =
                    canReadEnvironment(environment?.labels || {}) && canUseTool(kind, 'launch');
                  const loadingKey = `svc-${kind}`;

                  const handleServiceConsoleClick = async () => {
                    setLaunchError(null);
                    setLaunchStatus(null);
                    setOpenReadyUrl(null);
                    setCheckingRoute(loadingKey);
                    try {
                      if (kind === 'mysql') {
                        await openConsoleWithFallback(launchMySQLConsole, environmentName, {
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'mongodb') {
                        await openConsoleWithFallback(launchMongoDBConsole, environmentName, {
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'redis') {
                        await openConsoleWithFallback(launchRedisConsole, environmentName, {
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'postgresql') {
                        await openConsoleWithFallback(launchPostgreSQLConsole, environmentName, {
                          timeoutMs: postgresqlConsoleLaunchTimeoutMs,
                          timeoutMessage: postgresqlConsoleLaunchTimeoutMessage,
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'memcached') {
                        openInNewTab(
                          `/api/admin/memcached/${encodeURIComponent(environmentName)}/stats`,
                        );
                      }
                    } catch (error) {
                      setLaunchError(serviceLaunchErrorMessage(error, kind));
                    } finally {
                      setCheckingRoute('');
                      setLaunchStatus(null);
                    }
                  };

                  return (
                    <PermissionGuard key={kind} tool={kind} action="launch" fallback={null}>
                      <button
                        type="button"
                        onClick={canLaunch ? handleServiceConsoleClick : undefined}
                        disabled={!canLaunch || checkingRoute === loadingKey}
                        className={`rounded border px-3 py-2 text-sm ${canLaunch ? 'border-indigo-500 bg-indigo-950 text-indigo-100' : 'cursor-not-allowed border-slate-700 bg-slate-900 text-slate-500'}`}
                        title={
                          !canLaunch
                            ? 'You do not have access to this tool for this environment'
                            : config.description
                        }
                      >
                        {checkingRoute === loadingKey
                          ? `Launching ${config.name}…`
                          : `Open ${config.name}`}
                      </button>
                    </PermissionGuard>
                  );
                })}
            </div>
          </section>
        ) : null}

        {canRenderDetails ? (
          <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
            <h2 className="text-lg font-medium">Proxy routes</h2>
            <p className="mt-1 text-sm text-content-secondary">
              Current in-memory dynamic proxy routes discovered for this environment.
            </p>

            {proxyRoutesQuery.isLoading ? (
              <p className="mt-4 text-sm text-slate-500">Loading proxy routes…</p>
            ) : null}

            {proxyRoutesQuery.isError ? (
              <p className="mt-4 rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
                Failed to load proxy routes:{' '}
                {proxyRoutesQuery.error instanceof Error
                  ? proxyRoutesQuery.error.message
                  : 'Unknown error'}
              </p>
            ) : null}

            {!proxyRoutesQuery.isLoading &&
            !proxyRoutesQuery.isError &&
            routeBackedTools.length === 0 ? (
              <p className="mt-4 text-sm text-slate-500">No proxy routes available.</p>
            ) : null}

            {!proxyRoutesQuery.isLoading &&
            !proxyRoutesQuery.isError &&
            routeBackedTools.length > 0 ? (
              <div className="mt-4 overflow-x-auto">
                <table className="min-w-full border-separate border-spacing-y-2 text-sm">
                  <thead>
                    <tr className="text-left text-xs text-slate-400">
                      <th className="px-3 py-2">Tool</th>
                      <th className="px-3 py-2">Target service</th>
                      <th className="px-3 py-2">Scheme</th>
                      <th className="px-3 py-2">Status</th>
                      <th className="px-3 py-2">Route path</th>
                    </tr>
                  </thead>
                  <tbody>
                    {routeBackedTools.map((route) => (
                      <tr
                        key={`${route.kind}-${route.service.namespace}-${route.service.name}`}
                        className="bg-slate-950/50"
                      >
                        <td className="rounded-l-md px-3 py-3 text-slate-100">{route.kind}</td>
                        <td className="px-3 py-3 text-slate-300">{routeTargetLabel(route)}</td>
                        <td className="px-3 py-3 text-slate-400">{route.scheme}</td>
                        <td className="px-3 py-3 text-emerald-200">{route.status}</td>
                        <td className="rounded-r-md px-3 py-3">
                          <PermissionGuard tool={route.kind} action="read" fallback={null}>
                            <a
                              href={route.route}
                              target="_blank"
                              rel="noreferrer noopener"
                              className="text-indigo-200 hover:text-indigo-100"
                            >
                              {route.route}
                            </a>
                          </PermissionGuard>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            ) : null}
          </section>
        ) : null}

        {canRenderDetails ? (
          <LogsViewer environmentName={environmentName} canRead={canUseTool('logs', 'read')} />
        ) : null}

        {canRenderDetails ? (
          <section className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6">
            <h2 className="text-lg font-medium">Discovered services</h2>
            <p className="mt-1 text-sm text-content-secondary">
              Showing all services detected for{' '}
              <span className="font-semibold">{environmentName || '—'}</span>.
            </p>

            {services.length === 0 ? (
              <p className="mt-4 text-slate-500">No database services discovered.</p>
            ) : (
              <>
                <div className="mt-4 space-y-3 md:hidden">
                  {services.map((service) => {
                    const kind = toEnvironmentToolKind(service.kind);
                    const endpoints = dedupe(getServiceEndpointCandidates(service, kind));
                    const portEndpoints = getServicePortEndpoints(service);

                    return (
                      <div
                        key={`${service.namespace}/${service.name}-card`}
                        className="rounded-lg border border-slate-800 bg-slate-950/60 p-3"
                      >
                        <div className="flex items-start justify-between gap-3">
                          <div className="min-w-0">
                            <p className="truncate text-sm font-semibold text-slate-100">
                              {service.name}
                            </p>
                            <p className="mt-1 text-xs text-slate-500">{service.namespace}</p>
                          </div>
                          <span className="rounded border border-slate-700 bg-slate-800 px-2 py-1 text-xs text-slate-200">
                            {service.kind}
                          </span>
                        </div>
                        <div className="mt-3 space-y-2 text-xs">
                          <div>
                            <p className="mb-1 uppercase tracking-[0.14em] text-slate-500">
                              Endpoints
                            </p>
                            <EndpointList endpoints={endpoints} />
                          </div>
                          <div>
                            <p className="mb-1 uppercase tracking-[0.14em] text-slate-500">Ports</p>
                            <EndpointList endpoints={portEndpoints} />
                          </div>
                        </div>
                      </div>
                    );
                  })}
                </div>
                <div className="mt-4 hidden overflow-x-auto md:block">
                  <table className="min-w-full border-separate border-spacing-y-2 text-sm">
                    <thead>
                      <tr className="text-left text-xs text-slate-400">
                        <th className="px-3 py-2">Service</th>
                        <th className="px-3 py-2">Kind</th>
                        <th className="px-3 py-2">Namespace</th>
                        <th className="px-3 py-2">Endpoints</th>
                        <th className="px-3 py-2">Ports</th>
                      </tr>
                    </thead>
                    <tbody>
                      {services.map((service) => {
                        const kind = toEnvironmentToolKind(service.kind);
                        const endpoints = dedupe(getServiceEndpointCandidates(service, kind));
                        const portEndpoints = getServicePortEndpoints(service);

                        return (
                          <tr
                            key={`${service.namespace}/${service.name}`}
                            className="bg-slate-950/50"
                          >
                            <td className="rounded-l-md px-3 py-3">{service.name}</td>
                            <td className="px-3 py-3">{service.kind}</td>
                            <td className="px-3 py-3">{service.namespace}</td>
                            <td className="px-3 py-3">
                              <EndpointList endpoints={endpoints} />
                            </td>
                            <td className="rounded-r-md px-3 py-3">
                              <EndpointList endpoints={portEndpoints} />
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              </>
            )}
          </section>
        ) : null}

        {canRenderDetails ? (
          <section className="rounded-xl border border-slate-800 bg-slate-900/70 p-4 md:p-6">
            <h2 className="text-lg font-medium">Application admin UI</h2>
            <p className="mt-1 text-sm text-slate-400">
              Discovered admin UIs for this environment and available gateway route.
            </p>

            {adminUIsQuery.isLoading ? (
              <p className="mt-3 text-sm text-slate-400">Loading admin UI list…</p>
            ) : null}

            {adminUIsQuery.isError ? (
              <p className="mt-3 rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
                Failed to load admin UIs:{' '}
                {adminUIsQuery.error instanceof Error
                  ? adminUIsQuery.error.message
                  : 'Unknown error'}
              </p>
            ) : null}

            {!adminUIsQuery.isLoading && !adminUIsQuery.isError && !hasAdminUICards ? (
              <p className="mt-3 text-sm text-slate-500">No admin UI services discovered.</p>
            ) : null}

            {!adminUIsQuery.isLoading && !adminUIsQuery.isError && hasAdminUICards ? (
              <div className="mt-4 space-y-3">
                {adminUIRoutes.map((route) => {
                  const routeDisplayName = adminUIDisplayName(route);
                  const canLaunch =
                    canReadEnvironment(environment?.labels || {}) &&
                    canUseTool(route.kind, 'launch');

                  return (
                    <div
                      key={`${route.kind}-${route.service.namespace}/${route.service.name}`}
                      className="rounded border border-slate-800 bg-slate-950 p-3"
                    >
                      <p className="text-sm font-semibold text-slate-200">{routeDisplayName}</p>
                      <p className="text-xs text-slate-500">
                        {route.service.namespace}/{route.service.name}:{route.port}
                      </p>
                      <p className="mt-2 text-xs text-slate-400">
                        Route: <span className="text-slate-200">{route.route}</span>
                      </p>
                      {canLaunch ? (
                        <button
                          type="button"
                          onClick={async () => {
                            setLaunchError(null);
                            setLaunchStatus(null);
                            setOpenReadyUrl(null);
                            setCheckingRoute(route.route);
                            try {
                              if (route.kind === 'rabbitmq') {
                                await openConsoleWithFallback(
                                  launchRabbitMQConsole,
                                  environmentName,
                                  {
                                    statusKey: route.route,
                                    onStatus: setLaunchStatus,
                                  },
                                );
                              } else {
                                await checkProxyRoute(route.route);
                                openInNewTab(route.route);
                              }
                            } catch (error) {
                              setLaunchError(proxyLaunchErrorMessage(error, route.kind));
                            } finally {
                              setCheckingRoute('');
                              setLaunchStatus(null);
                            }
                          }}
                          disabled={checkingRoute === route.route}
                          className="mt-3 rounded border border-indigo-500 bg-indigo-950 px-3 py-2 text-sm text-indigo-100"
                        >
                          {checkingRoute === route.route
                            ? `Checking ${routeDisplayName}`
                            : `Open ${routeDisplayName}`}
                        </button>
                      ) : (
                        <button
                          type="button"
                          disabled
                          className="mt-3 cursor-not-allowed rounded border border-slate-700 bg-slate-900 px-3 py-2 text-sm text-slate-500"
                          title="You do not have access to this tool for this environment"
                        >
                          Open {routeDisplayName}
                        </button>
                      )}
                    </div>
                  );
                })}

                {onDemandAdminConsoleTools.map((kind) => {
                  const config = toolDefinitions[kind];
                  const canLaunch =
                    canReadEnvironment(environment?.labels || {}) && canUseTool(kind, 'launch');
                  const loadingKey = `admin-svc-${kind}`;

                  const handleServiceConsoleClick = async () => {
                    setLaunchError(null);
                    setLaunchStatus(null);
                    setOpenReadyUrl(null);
                    setCheckingRoute(loadingKey);
                    try {
                      if (kind === 'mysql') {
                        await openConsoleWithFallback(launchMySQLConsole, environmentName, {
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'mongodb') {
                        await openConsoleWithFallback(launchMongoDBConsole, environmentName, {
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'redis') {
                        await openConsoleWithFallback(launchRedisConsole, environmentName, {
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      } else if (kind === 'postgresql') {
                        await openConsoleWithFallback(launchPostgreSQLConsole, environmentName, {
                          timeoutMs: postgresqlConsoleLaunchTimeoutMs,
                          timeoutMessage: postgresqlConsoleLaunchTimeoutMessage,
                          statusKey: loadingKey,
                          onStatus: setLaunchStatus,
                        });
                      }
                    } catch (error) {
                      setLaunchError(serviceLaunchErrorMessage(error, kind));
                    } finally {
                      setCheckingRoute('');
                      setLaunchStatus(null);
                    }
                  };

                  return (
                    <div key={kind} className="rounded border border-slate-800 bg-slate-950 p-3">
                      <p className="text-sm font-semibold text-slate-200">{config.name} Console</p>
                      <p className="mt-1 text-xs text-slate-500">On-demand console:</p>
                      <p className="text-xs text-slate-400">
                        {environmentName} (pod spawned on first open)
                      </p>
                      <button
                        type="button"
                        onClick={canLaunch ? handleServiceConsoleClick : undefined}
                        disabled={!canLaunch || checkingRoute === loadingKey}
                        className={`mt-3 rounded border px-3 py-2 text-sm ${canLaunch ? 'border-indigo-500 bg-indigo-950 text-indigo-100' : 'cursor-not-allowed border-slate-700 bg-slate-900 text-slate-500'}`}
                        title={
                          canLaunch ? config.description : 'You do not have access to this tool'
                        }
                      >
                        {checkingRoute === loadingKey
                          ? `Launching ${config.name} Console…`
                          : `Open ${config.name} Console`}
                      </button>
                    </div>
                  );
                })}
              </div>
            ) : null}
          </section>
        ) : null}
      </PlatformShell>
    </ProtectedRoute>
  );
}
