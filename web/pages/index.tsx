import { ChangeEvent, KeyboardEvent, useEffect, useMemo, useState } from 'react';
import Link from 'next/link';
import { PlatformShell } from '../components/PlatformShell';
import { ProtectedRoute } from '../components/ProtectedRoute';
import { Badge, Button, Card, CardBody, Skeleton } from '../components/ui';
import { useAuth } from '../lib/auth';
import { isAbortError } from '../lib/abort.mjs';
import { diagnosticsFailureMessage, getInformerStatus } from '../lib/diagnosticsCore.mjs';
import {
  launchRabbitMQConsole,
  launchMySQLConsole,
  launchMongoDBConsole,
  launchRedisConsole,
  launchPostgreSQLConsole,
} from '../lib/api';
import { openLaunchedConsole, type ConsoleLauncher } from '../lib/consoleUtils';
import {
  useDiscoveryDiagnostics,
  useEnvironmentsHealth,
  useProxyRoutes,
  useServicesForEnvironments,
  useEnvironments,
} from '../lib/environmentHooks';
import {
  ownershipLabels,
  rbacEmptyStateMessage,
  rbacTroubleshootingExamples,
  shouldShowAdminRBACTroubleshooting,
} from '../lib/rbacMessaging.mjs';
import type {
  ApiEnvironment,
  ApiService,
  DiscoveryDiagnostics,
  EnvironmentHealthStatus,
  LabelFilter,
  EnrichedEnvironment,
  InformerDiagnostics,
  ProxyRoutes,
} from '../types/environment';
import type { AuthStatus } from '../types/auth';

const PAGE_SIZE_OPTIONS = [5, 10, 20, 50];
const STATUS_FILTER_OPTIONS = ['all', 'healthy', 'degraded', 'failed', 'terminating'] as const;
const VIEW_MODE_OPTIONS = ['detailed', 'compact'] as const;
const GROUP_SEPARATOR = '-';
const ENVIRONMENT_LABEL_EXAMPLE = `labels:
  envpilot.io/environment: "true"`;
const ENVIRONMENT_NAMESPACE_EXAMPLE = `apiVersion: v1
kind: Namespace
metadata:
  name: kan-1733-cms
  labels:
    envpilot.io/environment: "true"
    envpilot.io/team: payments`;

type SortOption = 'name' | 'proxy-desc' | 'proxy-asc';
type ProxyRouteFilter = 'all' | 'with' | 'without';
type StatusFilter = (typeof STATUS_FILTER_OPTIONS)[number];
type ViewMode = (typeof VIEW_MODE_OPTIONS)[number];
type BadgeTone = 'neutral' | 'brand' | 'success' | 'warning' | 'danger' | 'muted';

type ParsedLabelFilters = {
  filters: LabelFilter[];
  errors: string[];
};

function useDebouncedValue<T>(value: T, delayMs: number): T {
  const [debounced, setDebounced] = useState(value);

  useEffect(() => {
    const timeout = window.setTimeout(() => setDebounced(value), delayMs);
    return () => window.clearTimeout(timeout);
  }, [delayMs, value]);

  return debounced;
}

function parseLabelFilter(input: string): ParsedLabelFilters {
  const errors: string[] = [];
  const seen = new Set<string>();
  const filters = input
    .split(',')
    .map((token) => token.trim())
    .filter(Boolean)
    .map((token) => {
      const parts = token.split('=');
      if (parts.length > 2) {
        errors.push(`Invalid label filter "${token}". Use key or key=value.`);
        return null;
      }

      const [rawKey, rawValue] = parts;
      const key = rawKey?.trim();
      if (!key) {
        errors.push(`Invalid label filter "${token}". Label key is required.`);
        return null;
      }

      if (/\s/.test(key)) {
        errors.push(`Invalid label key "${key}". Label keys cannot contain spaces.`);
        return null;
      }

      if (typeof rawValue === 'undefined') {
        if (seen.has(key)) {
          errors.push(`Duplicate label filter "${key}".`);
          return null;
        }
        seen.add(key);
        return { key };
      }

      const value = rawValue.trim();
      const dedupeKey = `${key}=${value}`;
      if (seen.has(dedupeKey)) {
        errors.push(`Duplicate label filter "${dedupeKey}".`);
        return null;
      }
      seen.add(dedupeKey);

      return {
        key,
        value,
      };
    });

  return {
    filters: filters.filter(Boolean) as LabelFilter[],
    errors,
  };
}

function matchesLabelFilters(labels: Record<string, string>, filters: LabelFilter[]): boolean {
  if (filters.length === 0) {
    return true;
  }

  return filters.every((filter) => {
    if (!(filter.key in labels)) {
      return false;
    }

    if (filter.value === undefined) {
      return true;
    }

    return labels[filter.key] === filter.value;
  });
}

function normalizeLabels(labels: Record<string, string> | undefined) {
  return labels || {};
}

function uniqueLabelKeys(environments: ApiEnvironment[]): string[] {
  const keys = new Set<string>();
  for (const env of environments) {
    for (const labelKey of Object.keys(env.labels || {})) {
      keys.add(labelKey);
    }
  }
  return Array.from(keys).sort();
}

function formatDate(value: string): string {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }

  return date.toLocaleString();
}

function environmentOwner(labels: Record<string, string>): string {
  return labels['envpilot.io/team'] || labels.team || labels.owner || 'unassigned';
}

function environmentType(labels: Record<string, string>): string {
  return (
    labels['envpilot.io/type'] || labels.type || labels.environment || labels.env || 'environment'
  );
}

function formatTimestamp(value?: string): string {
  if (!value) {
    return 'Never';
  }

  const date = new Date(value);
  if (Number.isNaN(date.getTime()) || date.getUTCFullYear() < 2000) {
    return 'Never';
  }

  return date.toLocaleTimeString();
}

function formatDuration(value?: string): string {
  if (!value || value === '0s') {
    return 'n/a';
  }
  return value;
}

function timestampMs(value?: string): number | null {
  if (!value) {
    return null;
  }

  const timestamp = new Date(value).getTime();
  const date = new Date(value);
  return Number.isNaN(timestamp) || date.getUTCFullYear() < 2000 ? null : timestamp;
}

function formatAge(value?: string, nowMs = Date.now()): string {
  const timestamp = timestampMs(value);
  if (!timestamp) {
    return 'n/a';
  }

  const seconds = Math.max(0, Math.floor((nowMs - timestamp) / 1000));
  if (seconds < 60) {
    return `${seconds}s ago`;
  }

  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return `${minutes}m ago`;
  }

  const hours = Math.floor(minutes / 60);
  return `${hours}h ago`;
}

function formatSecondsAge(value?: number): string {
  if (typeof value !== 'number' || Number.isNaN(value)) {
    return 'n/a';
  }
  const seconds = Math.max(0, Math.floor(value));
  if (seconds < 60) {
    return `${seconds}s ago`;
  }
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return `${minutes}m ago`;
  }
  return `${Math.floor(minutes / 60)}h ago`;
}

function formatAgeFromMs(value?: number, nowMs = Date.now()): string {
  if (!value) {
    return 'n/a';
  }

  const seconds = Math.max(0, Math.floor((nowMs - value) / 1000));
  if (seconds < 60) {
    return `${seconds}s ago`;
  }

  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) {
    return `${minutes}m ago`;
  }

  const hours = Math.floor(minutes / 60);
  return `${hours}h ago`;
}

function statusTone(status: EnvironmentHealthStatus): BadgeTone {
  if (status === 'healthy') {
    return 'success';
  }
  if (status === 'failed') {
    return 'danger';
  }
  if (status === 'terminating') {
    return 'muted';
  }
  return 'warning';
}

function statusLabel(status: EnvironmentHealthStatus): string {
  return status
    .split('-')
    .map((part) => part.charAt(0).toUpperCase() + part.slice(1))
    .join(' ');
}

function formatProxyTools(tools: string[]): string {
  return tools.length === 0 ? 'No proxy tools' : [...tools].sort().join(', ');
}

function proxyStatusLabel(routeCount: number): string {
  return routeCount > 0 ? 'Proxy-ready' : 'No proxy';
}

function proxyFilterLabel(filter: ProxyRouteFilter): string {
  if (filter === 'with') {
    return 'with routes';
  }
  if (filter === 'without') {
    return 'without routes';
  }
  return 'all';
}

function deploymentStatus(env: EnrichedEnvironment): {
  label: string;
  tone: BadgeTone;
  detail: string;
} {
  const deployments = env.health?.components?.deployments;
  if (!deployments) {
    return { label: 'unknown', tone: 'muted', detail: 'No deployment telemetry' };
  }

  if (deployments.total === 0) {
    return { label: 'none', tone: 'muted', detail: 'No deployments discovered' };
  }

  if (deployments.ready === deployments.total) {
    return {
      label: 'ready',
      tone: 'success',
      detail: `${deployments.ready}/${deployments.total} deployments ready`,
    };
  }

  if (deployments.ready === 0) {
    return {
      label: 'blocked',
      tone: 'danger',
      detail: `${deployments.ready}/${deployments.total} deployments ready`,
    };
  }

  return {
    label: 'progressing',
    tone: 'warning',
    detail: `${deployments.ready}/${deployments.total} deployments ready`,
  };
}

const LAUNCHABLE_SERVICE_TOOLS = new Set(['mysql', 'mongodb', 'redis', 'postgresql']);
const consoleLaunchers: Record<string, ConsoleLauncher> = {
  mysql: launchMySQLConsole,
  mongodb: launchMongoDBConsole,
  rabbitmq: launchRabbitMQConsole,
  redis: launchRedisConsole,
  postgresql: launchPostgreSQLConsole,
};

function EnvironmentCard({ env, mode }: { env: EnrichedEnvironment; mode: ViewMode }) {
  const owner = environmentOwner(env.labels);
  const type = environmentType(env.labels);
  const deployment = deploymentStatus(env);
  const isCompact = mode === 'compact';
  const createdAge = formatAge(env.createdAt);
  const [connectingTool, setConnectingTool] = useState<string | null>(null);
  const [connectError, setConnectError] = useState<string | null>(null);
  const [openReadyUrl, setOpenReadyUrl] = useState<string | null>(null);

  const handleToolConnect = async (tool: string) => {
    setConnectError(null);
    setOpenReadyUrl(null);
    setConnectingTool(tool);
    try {
      const launcher = consoleLaunchers[tool];
      if (launcher) {
        const result = await openLaunchedConsole(launcher, env.name, {
          statusKey: `${env.name}:${tool}`,
          ...(tool === 'postgresql'
            ? {
                timeoutMs: 60_000,
                timeoutMessage:
                  'PostgreSQL console is taking longer than expected to start. Please try again.',
              }
            : {}),
        });
        if (!result.openedInTab) {
          setOpenReadyUrl(result.url);
        }
      } else {
        window.open(
          `/proxy/${encodeURIComponent(tool)}/${encodeURIComponent(env.name)}`,
          '_blank',
          'noopener,noreferrer',
        );
      }
    } catch (error) {
      setConnectError(error instanceof Error ? error.message : `Failed to connect to ${tool}`);
    } finally {
      setConnectingTool(null);
    }
  };

  return (
    <Card className="group transition hover:border-border-strong hover:bg-surface-hover">
      <CardBody className={isCompact ? 'p-3 md:p-4' : 'p-4 md:p-5'}>
        <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
          <div className="min-w-0 flex-1">
            <div className="flex flex-wrap items-center gap-2">
              <Link
                href={`/env/${encodeURIComponent(env.name)}`}
                className="truncate text-base font-semibold text-content-primary hover:text-brand-text"
              >
                {env.name}
              </Link>
              <Badge tone={statusTone(env.status)}>{statusLabel(env.status)}</Badge>
              <Badge tone={env.proxyRouteCount > 0 ? 'success' : 'muted'}>
                {proxyStatusLabel(env.proxyRouteCount)}
              </Badge>
              <Badge tone="brand">{type}</Badge>
            </div>
            <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-content-secondary">
              <span>
                Namespace: <span className="text-content-primary">{env.namespaceForDisplay}</span>
              </span>
              <span>
                Owner: <span className="text-content-primary">{owner}</span>
              </span>
              <span title={formatDate(env.createdAt)}>
                Age: <span className="text-content-primary">{createdAge}</span>
              </span>
              <span>
                Deployments: <span className="text-content-primary">{deployment.detail}</span>
              </span>
            </div>
            {!isCompact && env.health?.message ? (
              <p className="mt-3 max-w-4xl text-sm text-content-secondary">{env.health.message}</p>
            ) : null}
          </div>

          <div className="flex shrink-0 flex-wrap gap-2 opacity-100 transition lg:justify-end lg:opacity-70 lg:group-hover:opacity-100">
            <Link
              href={`/env/${encodeURIComponent(env.name)}`}
              className="inline-flex h-8 items-center justify-center rounded-md border border-brand bg-brand-muted/70 px-2.5 text-xs font-medium text-brand-text hover:border-brand-hover"
            >
              Details
            </Link>
            {env.tools
              .filter((tool) => env.proxyTools.includes(tool) || LAUNCHABLE_SERVICE_TOOLS.has(tool))
              .slice(0, isCompact ? 2 : 5)
              .map((tool) => {
                const isConnecting = connectingTool === tool;
                return (
                  <button
                    key={`${env.name}-quick-${tool}`}
                    type="button"
                    disabled={isConnecting}
                    onClick={() => void handleToolConnect(tool)}
                    className="inline-flex h-8 items-center justify-center rounded-md border border-surface-border bg-surface px-2.5 text-xs font-medium text-content-primary hover:border-brand hover:text-brand-text disabled:cursor-wait disabled:opacity-60"
                  >
                    {isConnecting ? `${tool}…` : tool}
                  </button>
                );
              })}
          </div>
        </div>

        {!isCompact ? (
          <div className="mt-4 grid gap-3 md:grid-cols-3">
            <div className="rounded-md border border-surface-border bg-surface/70 p-3">
              <p className="text-xs uppercase tracking-[0.14em] text-content-muted">Admin tools</p>
              <div className="mt-2 flex flex-wrap gap-1.5">
                {env.tools.length === 0 ? (
                  <span className="text-xs text-content-muted">No tools discovered</span>
                ) : (
                  env.tools.map((tool) => {
                    const hasConnection =
                      env.proxyTools.includes(tool) || LAUNCHABLE_SERVICE_TOOLS.has(tool);
                    if (!hasConnection) {
                      return (
                        <Badge key={`${env.name}-${tool}`} tone="neutral">
                          {tool}
                        </Badge>
                      );
                    }
                    const isConnecting = connectingTool === tool;
                    return (
                      <button
                        key={`${env.name}-${tool}`}
                        type="button"
                        disabled={isConnecting}
                        onClick={() => void handleToolConnect(tool)}
                        className="inline-flex items-center gap-1 rounded border border-surface-border bg-surface px-2 py-0.5 text-xs text-content-primary hover:border-brand hover:text-brand-text disabled:cursor-wait disabled:opacity-60"
                        title={`Connect to ${tool}`}
                      >
                        {isConnecting ? `${tool}…` : `${tool} →`}
                      </button>
                    );
                  })
                )}
              </div>
              {connectError ? (
                <p className="mt-1.5 text-xs text-status-error">{connectError}</p>
              ) : null}
              {openReadyUrl ? (
                <p className="mt-1.5 text-xs text-status-success">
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
                </p>
              ) : null}
            </div>
            <div className="rounded-md border border-surface-border bg-surface/70 p-3">
              <p className="text-xs uppercase tracking-[0.14em] text-content-muted">
                Proxy availability
              </p>
              <p className="mt-2 text-sm text-content-primary">
                {env.proxyRouteCount} active route(s)
              </p>
              <p className="mt-1 truncate text-xs text-content-muted">
                {formatProxyTools(env.proxyTools)}
              </p>
            </div>
            <div className="rounded-md border border-surface-border bg-surface/70 p-3">
              <p className="text-xs uppercase tracking-[0.14em] text-content-muted">
                Deployment status
              </p>
              <div className="mt-2">
                <Badge tone={deployment.tone}>{deployment.label}</Badge>
              </div>
              <p className="mt-1 text-xs text-content-muted">{deployment.detail}</p>
            </div>
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}

type EnrichedEnvironmentGroup = {
  name: string;
  environments: EnrichedEnvironment[];
  aggregateStatus: EnvironmentHealthStatus;
};

function groupEnvironments(
  envs: EnrichedEnvironment[],
  separator: string,
): EnrichedEnvironmentGroup[] {
  // Pass 1: count how many envs share each separator-aligned prefix.
  const prefixCount = new Map<string, number>();
  for (const env of envs) {
    const parts = env.name.split(separator);
    for (let i = 1; i < parts.length; i++) {
      const prefix = parts.slice(0, i).join(separator);
      prefixCount.set(prefix, (prefixCount.get(prefix) ?? 0) + 1);
    }
  }

  // Pass 2: assign each env to its longest prefix with count ≥ 2.
  const assignment = new Map<string, string>();
  for (const env of envs) {
    const parts = env.name.split(separator);
    let group = env.name;
    for (let i = parts.length - 1; i >= 1; i--) {
      const prefix = parts.slice(0, i).join(separator);
      if ((prefixCount.get(prefix) ?? 0) >= 2) {
        group = prefix;
        break;
      }
    }
    assignment.set(env.name, group);
  }

  // Singleton rule: a prefix group with only one member reverts to the full namespace name.
  const memberCount = new Map<string, number>();
  for (const g of assignment.values()) {
    memberCount.set(g, (memberCount.get(g) ?? 0) + 1);
  }
  for (const [name, g] of assignment) {
    if (memberCount.get(g) === 1) {
      assignment.set(name, name);
    }
  }

  // Build ordered groups.
  const grouped = new Map<string, EnrichedEnvironment[]>();
  const order: string[] = [];
  for (const env of envs) {
    const groupName = assignment.get(env.name)!;
    if (!grouped.has(groupName)) {
      grouped.set(groupName, []);
      order.push(groupName);
    }
    grouped.get(groupName)!.push(env);
  }

  const statusPriority: Record<EnvironmentHealthStatus, number> = {
    failed: 0,
    terminating: 1,
    degraded: 2,
    healthy: 3,
  };
  return order.map((name) => {
    const environments = grouped.get(name)!;
    const aggregateStatus = environments.reduce<EnvironmentHealthStatus>((worst, env) => {
      return statusPriority[env.status] < statusPriority[worst] ? env.status : worst;
    }, 'healthy');
    return { name, environments, aggregateStatus };
  });
}

function EnvironmentGroupCard({
  group,
  mode,
}: {
  group: EnrichedEnvironmentGroup;
  mode: ViewMode;
}) {
  const [expanded, setExpanded] = useState(group.environments.length === 1);

  return (
    <Card className="overflow-hidden border-slate-700">
      <button
        type="button"
        onClick={() => setExpanded((prev) => !prev)}
        className="flex w-full items-center justify-between gap-3 p-4 text-left hover:bg-slate-800/50 md:p-5"
        aria-expanded={expanded}
      >
        <div className="flex flex-wrap items-center gap-2">
          <span className="text-base font-semibold text-slate-100">{group.name}</span>
          <Badge tone={statusTone(group.aggregateStatus)}>
            {statusLabel(group.aggregateStatus)}
          </Badge>
          <Badge tone="neutral">
            {group.environments.length} namespace{group.environments.length !== 1 ? 's' : ''}
          </Badge>
        </div>
        <span className="shrink-0 text-xs text-slate-400">
          {expanded ? '▲ collapse' : '▼ expand'}
        </span>
      </button>
      {expanded ? (
        <div className="border-t border-slate-700/60 bg-slate-950/30">
          <div className="space-y-2 p-3">
            {group.environments.map((env) => (
              <EnvironmentCard key={env.name} env={env} mode={mode} />
            ))}
          </div>
        </div>
      ) : (
        <div className="border-t border-slate-700/40 bg-slate-950/20 px-4 py-2 md:px-5">
          <p className="text-xs text-slate-500">
            {group.environments.map((env) => env.name).join(' · ')}
          </p>
        </div>
      )}
    </Card>
  );
}

function statusFilterLabel(filter: StatusFilter): string {
  return filter === 'all' ? 'all' : statusLabel(filter);
}

function EmptyState({
  title,
  message,
  guidance,
  actions,
}: {
  title: string;
  message: string;
  guidance?: string;
  actions?: Array<{
    label: string;
    onClick?: () => void;
    href?: string;
    variant?: 'primary' | 'secondary';
  }>;
}) {
  return (
    <div className="rounded-lg border border-dashed border-slate-700 bg-slate-950/40 px-6 py-10 text-center">
      <div className="mx-auto mb-4 h-10 w-10 rounded-lg border border-slate-700 bg-slate-900" />
      <h3 className="text-base font-semibold text-slate-100">{title}</h3>
      <p className="mx-auto mt-2 max-w-xl text-sm text-slate-400">{message}</p>
      {guidance ? (
        <p className="mx-auto mt-3 max-w-xl text-xs leading-5 text-slate-500">{guidance}</p>
      ) : null}
      {actions && actions.length > 0 ? (
        <div className="mt-5 flex flex-wrap justify-center gap-2">
          {actions.map((action) => {
            const className =
              action.variant === 'secondary'
                ? 'rounded-md border border-slate-700 px-3 py-2 text-sm text-slate-200 hover:border-slate-500'
                : 'rounded-md border border-indigo-500 bg-indigo-950/50 px-3 py-2 text-sm text-indigo-100 hover:border-indigo-300';

            if (action.href) {
              return (
                <a key={action.label} href={action.href} className={className}>
                  {action.label}
                </a>
              );
            }

            return (
              <button
                key={action.label}
                type="button"
                onClick={action.onClick}
                className={className}
              >
                {action.label}
              </button>
            );
          })}
        </div>
      ) : null}
    </div>
  );
}

function StatusBanner({
  title,
  message,
  action,
}: {
  title: string;
  message: string;
  action?: { label: string; onClick: () => void };
}) {
  return (
    <div className="rounded-lg border border-amber-700/70 bg-amber-950/30 px-4 py-3 text-sm text-amber-100">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <p className="font-semibold">{title}</p>
          <p className="mt-1 text-amber-100/80">{message}</p>
        </div>
        {action ? (
          <button
            type="button"
            onClick={action.onClick}
            className="rounded-md border border-amber-600 px-3 py-2 text-xs font-semibold text-amber-50 hover:border-amber-300"
          >
            {action.label}
          </button>
        ) : null}
      </div>
    </div>
  );
}

function RBACTroubleshootingPanel({
  permissions,
  visible,
}: {
  permissions: { role: string; teams: string[] } | null;
  visible: boolean;
}) {
  if (!visible) {
    return null;
  }

  return (
    <div className="mt-5 rounded-lg border border-indigo-800 bg-indigo-950/20 p-4 text-left">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h4 className="text-sm font-semibold text-indigo-100">RBAC troubleshooting</h4>
          <p className="mt-1 text-xs leading-5 text-indigo-100/75">
            Admin-only debug hints. These show authorization metadata, not credentials or secret
            values.
          </p>
        </div>
        <Link
          href="/settings#rbac"
          className="rounded-md border border-indigo-700 px-3 py-2 text-xs font-semibold text-indigo-100 hover:border-indigo-400"
        >
          RBAC / teams config
        </Link>
      </div>
      <dl className="mt-4 grid gap-3 text-xs sm:grid-cols-3">
        <div className="rounded-md border border-indigo-900 bg-slate-950/40 p-3">
          <dt className="text-indigo-200/70">Current role</dt>
          <dd className="mt-1 font-semibold text-indigo-50">{permissions?.role || 'unknown'}</dd>
        </div>
        <div className="rounded-md border border-indigo-900 bg-slate-950/40 p-3">
          <dt className="text-indigo-200/70">Current teams</dt>
          <dd className="mt-1 font-semibold text-indigo-50">
            {permissions?.teams?.length ? permissions.teams.join(', ') : 'none'}
          </dd>
        </div>
        <div className="rounded-md border border-indigo-900 bg-slate-950/40 p-3">
          <dt className="text-indigo-200/70">Ownership labels</dt>
          <dd className="mt-1 font-semibold text-indigo-50">{ownershipLabels.join(' / ')}</dd>
        </div>
      </dl>
      <ul className="mt-4 space-y-2 text-xs leading-5 text-indigo-100/75">
        {rbacTroubleshootingExamples(permissions)
          .slice(3)
          .map((item) => (
            <li key={item}>{item}</li>
          ))}
      </ul>
    </div>
  );
}

function CopyableCodeBlock({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    } catch {
      setCopied(false);
    }
  };

  return (
    <div className="rounded-lg border border-slate-800 bg-slate-950/70 text-left">
      <div className="flex items-center justify-between gap-3 border-b border-slate-800 px-4 py-2">
        <span className="text-xs font-semibold uppercase tracking-[0.14em] text-slate-400">
          {label}
        </span>
        <Button type="button" size="sm" variant="ghost" onClick={copy}>
          {copied ? 'Copied' : 'Copy'}
        </Button>
      </div>
      <pre className="overflow-x-auto px-4 py-3 text-xs leading-5 text-slate-200">
        <code>{value}</code>
      </pre>
    </div>
  );
}

function EnvironmentDiscoveryOnboarding({ onRefresh }: { onRefresh: () => void }) {
  return (
    <div className="rounded-lg border border-dashed border-indigo-800 bg-slate-950/50 p-4 md:p-6">
      <div className="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
        <div className="max-w-2xl">
          <p className="text-xs font-semibold uppercase tracking-[0.18em] text-indigo-300">
            Environment registration guide
          </p>
          <h3 className="mt-2 text-lg font-semibold text-slate-50">
            No environments discovered yet
          </h3>
          <p className="mt-2 text-sm leading-6 text-slate-400">
            Environment Portal discovers environments from Kubernetes namespaces watched by
            informers. A namespace becomes an environment only when it has the required label below.
          </p>
        </div>
        <div className="flex flex-wrap gap-2">
          <Button type="button" onClick={onRefresh}>
            Refresh discovery
          </Button>
          <a
            href="#discovery-diagnostics"
            className="inline-flex h-10 items-center justify-center rounded-md border border-slate-700 bg-slate-900 px-3 text-sm font-medium text-slate-200 hover:border-slate-500"
          >
            View diagnostics
          </a>
        </div>
      </div>

      <div className="mt-6 grid gap-4 lg:grid-cols-[minmax(0,1fr)_minmax(280px,0.8fr)]">
        <div className="space-y-4">
          <CopyableCodeBlock label="Required labels" value={ENVIRONMENT_LABEL_EXAMPLE} />
          <CopyableCodeBlock label="Namespace example" value={ENVIRONMENT_NAMESPACE_EXAMPLE} />
        </div>

        <div className="space-y-4">
          <div className="rounded-lg border border-slate-800 bg-slate-900/70 p-4">
            <h4 className="text-sm font-semibold text-slate-100">How discovery works</h4>
            <ol className="mt-3 space-y-2 text-sm leading-6 text-slate-400">
              <li>1. The gateway watches Kubernetes namespaces with a shared informer.</li>
              <li>
                2. Namespaces labeled{' '}
                <code className="text-slate-200">envpilot.io/environment=true</code> are cached as
                environments.
              </li>
              <li>
                3. Services inside those namespaces are mapped to database, queue, and admin UI
                tools.
              </li>
            </ol>
          </div>

          <div className="rounded-lg border border-slate-800 bg-slate-900/70 p-4">
            <h4 className="text-sm font-semibold text-slate-100">Troubleshooting checklist</h4>
            <ul className="mt-3 space-y-2 text-sm leading-6 text-slate-400">
              <li>Check the namespace exists in the active cluster.</li>
              <li>
                Verify <code className="text-slate-200">{'envpilot.io/environment: "true"'}</code>{' '}
                is present and quoted.
              </li>
              <li>
                Add <code className="text-slate-200">envpilot.io/team</code> or{' '}
                <code className="text-slate-200">envpilot.io/owner</code> when RBAC filtering is
                enabled.
              </li>
              <li>
                Use diagnostics to confirm Kubernetes connectivity and informer sync timestamps.
              </li>
              <li>
                Refresh discovery after applying labels if the informer has not emitted an event
                yet.
              </li>
            </ul>
          </div>
        </div>
      </div>
    </div>
  );
}

function FilterSkeleton() {
  return (
    <div className="space-y-4">
      <div className="grid gap-3 md:grid-cols-2">
        <div className="space-y-2">
          <div className="h-4 w-36 animate-pulse rounded bg-slate-800" />
          <div className="h-10 animate-pulse rounded-md bg-slate-950" />
        </div>
        <div className="space-y-2">
          <div className="h-4 w-56 animate-pulse rounded bg-slate-800" />
          <div className="h-10 animate-pulse rounded-md bg-slate-950" />
        </div>
      </div>
      <div className="flex flex-wrap gap-2">
        {[0, 1, 2, 3, 4].map((item) => (
          <div key={item} className="h-7 w-24 animate-pulse rounded-full bg-slate-800" />
        ))}
      </div>
    </div>
  );
}

function EnvironmentCardsSkeleton({ rows = 5 }: { rows?: number }) {
  return (
    <div className="space-y-3">
      {Array.from({ length: rows }).map((_, row) => (
        <Card key={row}>
          <CardBody className="space-y-4">
            <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
              <div className="space-y-2">
                <Skeleton className="h-5 w-52" />
                <Skeleton className="h-4 w-96 max-w-full" />
              </div>
              <div className="flex gap-2">
                <Skeleton className="h-8 w-20" />
                <Skeleton className="h-8 w-20" />
              </div>
            </div>
            <div className="grid gap-3 md:grid-cols-3">
              <Skeleton className="h-20" />
              <Skeleton className="h-20" />
              <Skeleton className="h-20" />
            </div>
          </CardBody>
        </Card>
      ))}
    </div>
  );
}

function RefreshIndicator({ visible, label = 'Updating' }: { visible: boolean; label?: string }) {
  if (!visible) {
    return null;
  }

  return (
    <span className="inline-flex items-center gap-2 rounded-full border border-brand bg-brand-muted/50 px-3 py-1 text-xs text-brand-text">
      <span className="h-2 w-2 animate-pulse rounded-full bg-brand-hover" />
      {label}
    </span>
  );
}

function HealthDot({ status, title }: { status: 'ok' | 'warning' | 'error'; title?: string }) {
  const className =
    status === 'ok'
      ? 'bg-status-ok'
      : status === 'warning'
        ? 'bg-status-warning'
        : 'bg-status-error';

  return <span className={`inline-block h-2.5 w-2.5 rounded-full ${className}`} title={title} />;
}

function informerStatus(informer?: InformerDiagnostics): 'ok' | 'warning' | 'error' {
  if (!informer) {
    return 'warning';
  }
  return getInformerStatus({
    synced: informer.synced,
    status: informer.status,
    signalAgeSeconds: informer.lastEventAgeSeconds,
    staleThresholdSeconds: informer.staleThresholdSeconds,
  });
}

function informerSignalTimestamp(informer?: InformerDiagnostics): string | undefined {
  const candidates = [informer?.lastEventAt, informer?.lastSyncAt].filter(Boolean) as string[];
  return candidates.sort().at(-1);
}

function informerLagStatus(
  informers: Array<InformerDiagnostics | undefined>,
  nowMs = Date.now(),
): 'ok' | 'warning' | 'error' {
  const knownInformers = informers.filter(Boolean) as InformerDiagnostics[];
  if (knownInformers.length === 0) {
    return 'warning';
  }

  if (knownInformers.some((informer) => informerStatus(informer) === 'error')) {
    return 'error';
  }
  if (knownInformers.some((informer) => informerStatus(informer) === 'warning')) {
    return 'warning';
  }

  const latestSignal = knownInformers
    .map((informer) => timestampMs(informerSignalTimestamp(informer)))
    .filter((value): value is number => value !== null)
    .sort((left, right) => right - left)[0];

  if (!latestSignal) {
    return 'warning';
  }

  const lagMs = Math.max(0, nowMs - latestSignal);
  if (lagMs > 15 * 60 * 1000) {
    return 'error';
  }
  if (lagMs > 5 * 60 * 1000) {
    return 'warning';
  }
  return 'ok';
}

function informerSignalAgeLabel(informer: InformerDiagnostics | undefined, nowMs: number): string {
  return typeof informer?.lastEventAgeSeconds === 'number'
    ? formatSecondsAge(informer.lastEventAgeSeconds)
    : formatAge(informerSignalTimestamp(informer), nowMs);
}

function authStatusLabel(status: AuthStatus, authDisabled: boolean): string {
  if (authDisabled) {
    return 'disabled';
  }
  if (status === 'authenticated') {
    return 'authenticated';
  }
  if (status === 'unauthenticated') {
    return 'required';
  }
  return status;
}

function authHealthStatus(status: AuthStatus, authDisabled: boolean): 'ok' | 'warning' | 'error' {
  if (authDisabled) {
    return 'warning';
  }
  if (status === 'authenticated') {
    return 'ok';
  }
  if (status === 'error') {
    return 'error';
  }
  return 'warning';
}

function DiagnosticsMetric({
  label,
  value,
  status,
  detail,
}: {
  label: string;
  value: string | number;
  status: 'ok' | 'warning' | 'error';
  detail?: string;
}) {
  return (
    <div className="rounded-md border border-surface-border bg-surface/80 p-3">
      <div className="flex items-center justify-between gap-3">
        <span className="text-xs text-content-secondary">{label}</span>
        <HealthDot status={status} />
      </div>
      <p className="mt-2 text-2xl font-semibold text-content-primary">{value}</p>
      {detail ? <p className="mt-1 truncate text-xs text-content-muted">{detail}</p> : null}
    </div>
  );
}

function DiscoveryDiagnosticsWidget({
  diagnostics,
  uiRefreshedAt,
  loading,
  refreshing,
  error,
  onRetry,
  authStatus,
  authDisabled,
  authUser,
}: {
  diagnostics: DiscoveryDiagnostics | undefined;
  uiRefreshedAt?: number;
  loading: boolean;
  refreshing: boolean;
  error: unknown;
  onRetry: () => void;
  authStatus: AuthStatus;
  authDisabled: boolean;
  authUser?: string;
}) {
  const kubernetesStatus = diagnostics?.kubernetes.available ? 'ok' : 'error';
  const namespaceInformer = diagnostics?.informers.namespaces;
  const serviceInformer = diagnostics?.informers.services;
  const adminUIInformer = diagnostics?.informers.adminUI;
  const informers = [namespaceInformer, serviceInformer, adminUIInformer];
  const nowMs = Date.now();
  const lastSyncValues = informers
    .map((informer) => informer?.lastSyncAt)
    .filter((value): value is string => Boolean(value) && timestampMs(value) !== null)
    .sort();
  const lastSyncAt = lastSyncValues.at(-1);
  const latestInformerSignal = informers
    .map((informer) => informerSignalTimestamp(informer))
    .filter((value): value is string => Boolean(value) && timestampMs(value) !== null)
    .sort()
    .at(-1);
  const lagStatus = diagnostics?.informerLag?.status
    ? informerStatus({
        synced: true,
        status: diagnostics.informerLag.status,
        lastEventAgeSeconds: diagnostics.informerLag.ageSeconds,
        staleThresholdSeconds: diagnostics.informerLag.thresholdSeconds,
      })
    : informerLagStatus(informers, nowMs);
  const informerLagLabel =
    typeof diagnostics?.informerLag?.ageSeconds === 'number'
      ? formatSecondsAge(diagnostics.informerLag.ageSeconds)
      : formatAge(latestInformerSignal, nowMs);
  const serviceKindSummary = Object.entries(diagnostics?.services.byKind || {})
    .filter(([, count]) => count > 0)
    .map(([kind, count]) => `${kind}: ${count}`)
    .join(', ');
  const rawWatchedServices =
    diagnostics?.services.rawWatchedServices ??
    diagnostics?.rawWatchedServices ??
    diagnostics?.services.count ??
    0;
  const servicesInEnvironmentNamespaces =
    diagnostics?.services.servicesInEnvironmentNamespaces ??
    diagnostics?.servicesInEnvironmentNamespaces ??
    diagnostics?.services.count ??
    0;
  const ignoredHeadlessServices =
    diagnostics?.services.ignoredHeadlessServices ?? diagnostics?.ignoredHeadlessServices ?? 0;
  const ignoredNonEnvironmentServices =
    diagnostics?.services.ignoredNonEnvironmentServices ??
    diagnostics?.ignoredNonEnvironmentServices ??
    0;
  const classifiedServices =
    diagnostics?.services.classifiedServices ?? diagnostics?.services.count ?? 0;
  const adminUICandidates =
    diagnostics?.services.adminUiCandidates ??
    diagnostics?.adminUiCandidates ??
    diagnostics?.adminUI.count ??
    0;
  const generatedProxyRoutes =
    diagnostics?.proxyRoutes.generatedProxyRoutes ??
    diagnostics?.generatedProxyRoutes ??
    diagnostics?.proxyRoutes.active ??
    0;
  const routeCacheRefreshAt =
    diagnostics?.proxyRoutes.lastProxyRouteCacheRefreshAt ||
    diagnostics?.lastProxyRouteCacheRefreshAt;
  const routeCacheUpdateAt =
    diagnostics?.proxyRoutes.lastProxyRouteUpdateAt || diagnostics?.lastProxyRouteUpdateAt;
  const routeGenerationAt =
    diagnostics?.proxyRoutes.lastSuccessfulRouteGenerationAt ||
    diagnostics?.lastSuccessfulRouteGenerationAt ||
    routeCacheUpdateAt;
  const backendDiagnosticsGeneratedAt = diagnostics?.generatedAt || diagnostics?.updatedAt;
  const classifierWarnings =
    diagnostics?.services.lastClassifierWarnings || diagnostics?.classifierWarnings || [];
  const totalClassifierWarnings =
    diagnostics?.services.totalClassifierWarnings ?? classifierWarnings.length;
  const serviceDiagnosticHint =
    rawWatchedServices === 0
      ? 'Service informer has not observed any Services yet.'
      : classifiedServices === 0
        ? 'Services are being watched, but classifier did not match any service labels, names, or ports.'
        : adminUICandidates === 0
          ? 'Database or queue services are classified, but no HTTP admin UI services were found for route generation.'
          : generatedProxyRoutes === 0
            ? 'Admin UI candidates exist, but proxy route cache has not generated routes yet.'
            : 'Service discovery, classification, and route generation are producing inventory.';
  const authLabel = authStatusLabel(authStatus, authDisabled);
  const authStatusIndicator = authHealthStatus(authStatus, authDisabled);

  return (
    <section
      id="discovery-diagnostics"
      className="rounded-card border border-surface-border bg-surface-card/80 p-4 md:p-6"
    >
      <div className="mb-4 flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
        <div>
          <div className="flex flex-wrap items-center gap-3">
            <h2 className="text-lg font-medium">Discovery diagnostics</h2>
            <RefreshIndicator visible={refreshing} />
          </div>
          <p className="mt-1 text-sm text-content-secondary">
            Kubernetes discovery and proxy cache status.
          </p>
        </div>
        <button
          type="button"
          onClick={onRetry}
          className="self-start rounded-md border border-surface-border px-3 py-2 text-sm text-content-primary hover:border-border-strong md:self-auto"
        >
          Refresh
        </button>
      </div>

      {loading && !diagnostics ? (
        <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-6">
          {[0, 1, 2, 3, 4, 5].map((item) => (
            <div key={item} className="h-24 animate-pulse rounded-md bg-surface/80" />
          ))}
        </div>
      ) : error ? (
        <EmptyState
          title="Diagnostics unavailable"
          message={diagnosticsFailureMessage(error)}
          guidance="Diagnostics are used to determine whether Kubernetes discovery, informers, or the proxy route cache are responsible for empty dashboard results."
          actions={[{ label: 'Retry diagnostics', onClick: onRetry }]}
        />
      ) : (
        <>
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-6">
            <DiagnosticsMetric
              label="Kubernetes"
              value={diagnostics?.kubernetes.status || 'unknown'}
              status={kubernetesStatus}
              detail={diagnostics?.kubernetes.serverVersion || 'API connectivity'}
            />
            <DiagnosticsMetric
              label="Namespaces"
              value={diagnostics?.namespaces.count ?? 0}
              status={informerStatus(namespaceInformer)}
              detail={`sync ${formatDuration(namespaceInformer?.syncDuration)}`}
            />
            <DiagnosticsMetric
              label="Services"
              value={rawWatchedServices}
              status={informerStatus(serviceInformer)}
              detail={`classified ${classifiedServices}, env ${servicesInEnvironmentNamespaces}`}
            />
            <DiagnosticsMetric
              label="Proxy routes"
              value={generatedProxyRoutes}
              status={generatedProxyRoutes > 0 ? 'ok' : 'warning'}
              detail={`${adminUICandidates} admin UI candidate(s)`}
            />
            <DiagnosticsMetric
              label="Informer lag"
              value={informerLagLabel}
              status={lagStatus}
              detail={`last sync ${formatTimestamp(lastSyncAt)}`}
            />
            <DiagnosticsMetric
              label="Auth"
              value={authLabel}
              status={authStatusIndicator}
              detail={authUser || (authDisabled ? 'development mode' : 'session status')}
            />
          </div>

          <div className="mt-4 rounded-md border border-surface-border bg-surface/60 p-4">
            <div className="flex flex-col gap-2 md:flex-row md:items-start md:justify-between">
              <div>
                <h3 className="text-sm font-medium text-content-primary">
                  Service discovery pipeline
                </h3>
                <p className="mt-1 text-sm text-content-secondary">{serviceDiagnosticHint}</p>
              </div>
              <RefreshIndicator visible={refreshing} />
            </div>
            <div className="mt-4 grid gap-3 text-sm sm:grid-cols-2 lg:grid-cols-6">
              <DiagnosticsMetric
                label="Raw watched"
                value={rawWatchedServices}
                status={rawWatchedServices > 0 ? 'ok' : 'warning'}
              />
              <DiagnosticsMetric
                label="In environments"
                value={servicesInEnvironmentNamespaces}
                status={servicesInEnvironmentNamespaces > 0 ? 'ok' : 'warning'}
              />
              <DiagnosticsMetric
                label="Ignored headless"
                value={ignoredHeadlessServices}
                status="warning"
              />
              <DiagnosticsMetric
                label="Classified"
                value={classifiedServices}
                status={classifiedServices > 0 ? 'ok' : 'warning'}
                detail={serviceKindSummary || 'no service kinds'}
              />
              <DiagnosticsMetric
                label="Admin UIs"
                value={adminUICandidates}
                status={adminUICandidates > 0 ? 'ok' : 'warning'}
              />
              <DiagnosticsMetric
                label="Proxy routes"
                value={generatedProxyRoutes}
                status={generatedProxyRoutes > 0 ? 'ok' : 'warning'}
              />
            </div>
            <div className="mt-3 grid gap-2 text-xs text-content-muted md:grid-cols-2">
              <p>Ignored outside environments: {ignoredNonEnvironmentServices}</p>
              <p>UI data refreshed: {formatAgeFromMs(uiRefreshedAt, nowMs)}</p>
              <p>
                Backend diagnostics generated: {formatAge(backendDiagnosticsGeneratedAt, nowMs)}
              </p>
              <p>Route cache last refresh: {formatTimestamp(routeCacheRefreshAt)}</p>
              <p>Route cache last update: {formatTimestamp(routeCacheUpdateAt)}</p>
              <p>Last route generation: {formatTimestamp(routeGenerationAt)}</p>
              <p>
                Namespace informer last sync:{' '}
                {formatTimestamp(
                  diagnostics?.lastNamespaceInformerSync || namespaceInformer?.lastSyncAt,
                )}
              </p>
              <p>
                Namespace informer last event:{' '}
                {formatTimestamp(
                  diagnostics?.lastNamespaceEventAt || namespaceInformer?.lastEventAt,
                )}
              </p>
              <p>
                Service informer last sync:{' '}
                {formatTimestamp(
                  diagnostics?.lastServiceInformerSync || serviceInformer?.lastSyncAt,
                )}
              </p>
              <p>
                Service informer last event:{' '}
                {formatTimestamp(diagnostics?.lastServiceEventAt || serviceInformer?.lastEventAt)}
              </p>
              <p>Admin UI informer last sync: {formatTimestamp(adminUIInformer?.lastSyncAt)}</p>
              <p>Admin UI informer last event: {formatTimestamp(adminUIInformer?.lastEventAt)}</p>
            </div>
            {classifierWarnings.length > 0 ? (
              <div className="mt-3 rounded-md border border-status-warning bg-status-warning-dim/40 p-3 text-xs text-status-warning">
                <div className="flex items-center justify-between">
                  <p className="font-medium">Classifier warnings</p>
                  {totalClassifierWarnings > classifierWarnings.length ? (
                    <span className="text-status-warning/70">
                      showing last {classifierWarnings.length} of {totalClassifierWarnings}
                    </span>
                  ) : (
                    <span className="text-status-warning/70">{totalClassifierWarnings} total</span>
                  )}
                </div>
                <ul className="mt-2 list-disc space-y-1 pl-4">
                  {classifierWarnings.map((warning) => (
                    <li key={warning}>{warning}</li>
                  ))}
                </ul>
              </div>
            ) : null}
          </div>

          <div className="mt-4 grid gap-3 text-xs text-content-secondary md:grid-cols-3">
            <div className="rounded-md border border-surface-border bg-surface/60 p-3">
              <div className="flex items-center gap-2 text-content-primary">
                <HealthDot
                  status={informerStatus(namespaceInformer)}
                  title={`Last event: ${informerSignalAgeLabel(namespaceInformer, nowMs)}`}
                />
                Namespace informer
              </div>
              <p className="mt-2">
                Sync latency: {formatDuration(namespaceInformer?.syncDuration)}
              </p>
              <p>Status: {namespaceInformer?.status || 'unknown'}</p>
              <p>Last event: {formatTimestamp(namespaceInformer?.lastEventAt)}</p>
              <p>Signal age: {informerSignalAgeLabel(namespaceInformer, nowMs)}</p>
              {(namespaceInformer?.watchdogRestartCount ?? 0) > 0 ? (
                <p className="mt-1 text-status-warning">
                  Watchdog restarts: {namespaceInformer?.watchdogRestartCount}
                  {namespaceInformer?.watchdogLastRestartAt
                    ? ` (last: ${formatTimestamp(namespaceInformer.watchdogLastRestartAt)})`
                    : ''}
                </p>
              ) : null}
            </div>
            <div className="rounded-md border border-surface-border bg-surface/60 p-3">
              <div className="flex items-center gap-2 text-content-primary">
                <HealthDot
                  status={informerStatus(serviceInformer)}
                  title={`Last event: ${informerSignalAgeLabel(serviceInformer, nowMs)}`}
                />
                Service informer
              </div>
              <p className="mt-2">Sync latency: {formatDuration(serviceInformer?.syncDuration)}</p>
              <p>Status: {serviceInformer?.status || 'unknown'}</p>
              <p>Last event: {formatTimestamp(serviceInformer?.lastEventAt)}</p>
              <p>Signal age: {informerSignalAgeLabel(serviceInformer, nowMs)}</p>
              <p className="mt-2 text-content-muted">
                {serviceKindSummary || 'No service kinds discovered'}
              </p>
              {(serviceInformer?.watchdogRestartCount ?? 0) > 0 ? (
                <p className="mt-1 text-status-warning">
                  Watchdog restarts: {serviceInformer?.watchdogRestartCount}
                  {serviceInformer?.watchdogLastRestartAt
                    ? ` (last: ${formatTimestamp(serviceInformer.watchdogLastRestartAt)})`
                    : ''}
                </p>
              ) : null}
            </div>
            <div className="rounded-md border border-surface-border bg-surface/60 p-3">
              <div className="flex items-center gap-2 text-content-primary">
                <HealthDot
                  status={informerStatus(adminUIInformer)}
                  title={`Last event: ${informerSignalAgeLabel(adminUIInformer, nowMs)}`}
                />
                Admin UI informer
              </div>
              <p className="mt-2">Discovered admin UIs: {diagnostics?.adminUI.count ?? 0}</p>
              <p>Sync latency: {formatDuration(adminUIInformer?.syncDuration)}</p>
              <p>Status: {adminUIInformer?.status || 'unknown'}</p>
              <p>Last event: {formatTimestamp(adminUIInformer?.lastEventAt)}</p>
              <p>Signal age: {informerSignalAgeLabel(adminUIInformer, nowMs)}</p>
              {(adminUIInformer?.watchdogRestartCount ?? 0) > 0 ? (
                <p className="mt-1 text-status-warning">
                  Watchdog restarts: {adminUIInformer?.watchdogRestartCount}
                  {adminUIInformer?.watchdogLastRestartAt
                    ? ` (last: ${formatTimestamp(adminUIInformer.watchdogLastRestartAt)})`
                    : ''}
                </p>
              ) : null}
            </div>
          </div>

          <p className="mt-3 text-xs text-content-muted">
            UI refresh age, backend diagnostics generation time, informer signals, and route cache
            timestamps are tracked separately.
          </p>

          {diagnostics?.kubernetes.error ? (
            <p className="mt-4 rounded-md border border-status-error bg-status-error-dim/40 px-3 py-2 text-sm text-status-error">
              Kubernetes error: {diagnostics.kubernetes.error}
            </p>
          ) : null}
        </>
      )}
    </section>
  );
}

export default function HomePage() {
  const [search, setSearch] = useState('');
  const [labelFilterInput, setLabelFilterInput] = useState('');
  const [selectedLabelKeys, setSelectedLabelKeys] = useState<string[]>([]);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(PAGE_SIZE_OPTIONS[1]);
  const [sortBy, setSortBy] = useState<SortOption>('proxy-desc');
  const [proxyRouteFilter, setProxyRouteFilter] = useState<ProxyRouteFilter>('all');
  const [statusFilter, setStatusFilter] = useState<StatusFilter>('all');
  const [viewMode, setViewMode] = useState<ViewMode>('detailed');
  const [groupView, setGroupView] = useState<boolean>(() => {
    if (typeof window === 'undefined') return true;
    const stored = localStorage.getItem('gateway-group-view');
    return stored === null ? true : stored === 'true';
  });
  const {
    authDisabled,
    canReadEnvironment,
    canUseTool,
    isAdmin,
    permissions,
    permissionsLoading,
    isLoading: authLoading,
    status: authStatus,
    user: authUser,
  } = useAuth();
  const debouncedSearch = useDebouncedValue(search, 350);
  const debouncedLabelFilterInput = useDebouncedValue(labelFilterInput, 350);

  const environmentsQuery = useEnvironments();
  const environments = useMemo(() => environmentsQuery.data || [], [environmentsQuery.data]);

  const serviceQueries = useServicesForEnvironments(environments.map((env) => env.name));
  const proxyRoutesQuery = useProxyRoutes();
  const proxyRoutes = useMemo(
    () => proxyRoutesQuery.data || ({} as ProxyRoutes),
    [proxyRoutesQuery.data],
  );
  const healthQuery = useEnvironmentsHealth();
  const diagnosticsQuery = useDiscoveryDiagnostics();
  const healthByEnvironment = useMemo(() => {
    const entries = healthQuery.data || [];
    return new Map(entries.map((item) => [item.environment, item]));
  }, [healthQuery.data]);

  const labelKeys = useMemo(() => uniqueLabelKeys(environments), [environments]);

  const parsedManualFilters = useMemo(
    () => parseLabelFilter(debouncedLabelFilterInput),
    [debouncedLabelFilterInput],
  );
  const selectedLabelFilters = useMemo(
    () => selectedLabelKeys.map((key) => ({ key })),
    [selectedLabelKeys],
  );
  const parsedFilters = useMemo(
    () => [...parsedManualFilters.filters, ...selectedLabelFilters],
    [parsedManualFilters.filters, selectedLabelFilters],
  );

  const enriched: EnrichedEnvironment[] = useMemo(() => {
    return environments
      .map((env, index) => {
        const serviceResult = serviceQueries[index];
        const services =
          serviceResult?.status === 'pending' || serviceResult?.status === 'error'
            ? []
            : (serviceResult?.data as ApiService[] | undefined) || [];
        const namespace = env.name;
        const labels = normalizeLabels(env.labels);
        if (!canReadEnvironment(labels)) {
          return null;
        }

        const filteredTools = services
          .map((service) => service.kind)
          .filter((kind, idx, array) => canUseTool(kind, 'read') && array.indexOf(kind) === idx);
        const environmentRoutes = proxyRoutes[env.name] || {};
        const proxyTools = Object.keys(environmentRoutes)
          .filter((kind) => canUseTool(kind, 'read'))
          .sort((left, right) => left.localeCompare(right));
        const proxyRouteCount = proxyTools.reduce<number>(
          (acc, kind) => acc + ((environmentRoutes[kind]?.length as number) || 0),
          0,
        );

        return {
          ...env,
          namespace,
          namespaceForDisplay: namespace,
          tools: filteredTools,
          proxyTools,
          proxyRouteCount,
          status: healthByEnvironment.get(env.name)?.status || 'degraded',
          health: healthByEnvironment.get(env.name),
        };
      })
      .filter((item): item is EnrichedEnvironment => item !== null);
  }, [
    canReadEnvironment,
    canUseTool,
    environments,
    healthByEnvironment,
    serviceQueries,
    proxyRoutes,
  ]);

  const filtered = useMemo(() => {
    const lowerSearch = debouncedSearch.trim().toLowerCase();

    const visible = enriched.filter((item) => {
      const nameMatch = item.name.toLowerCase().includes(lowerSearch);
      const namespaceMatch = item.namespaceForDisplay.toLowerCase().includes(lowerSearch);
      const labelMatch = matchesLabelFilters(item.labels, parsedFilters);
      const proxyMatch =
        proxyRouteFilter === 'all'
          ? true
          : proxyRouteFilter === 'with'
            ? item.proxyRouteCount > 0
            : item.proxyRouteCount === 0;
      const statusMatch = statusFilter === 'all' || item.status === statusFilter;

      return (
        (nameMatch || namespaceMatch || lowerSearch === '') &&
        labelMatch &&
        proxyMatch &&
        statusMatch
      );
    });

    if (sortBy === 'proxy-desc') {
      visible.sort((a, b) => b.proxyRouteCount - a.proxyRouteCount || a.name.localeCompare(b.name));
      return visible;
    }

    if (sortBy === 'proxy-asc') {
      visible.sort((a, b) => a.proxyRouteCount - b.proxyRouteCount || a.name.localeCompare(b.name));
      return visible;
    }

    return visible.sort((a, b) => a.name.localeCompare(b.name));
  }, [debouncedSearch, enriched, parsedFilters, sortBy, proxyRouteFilter, statusFilter]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const safePage = Math.min(page, totalPages);

  const paged = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return filtered.slice(start, start + pageSize);
  }, [safePage, filtered, pageSize]);

  const serviceQueriesFetching = serviceQueries.some((query) => query.isFetching);
  const loading = environmentsQuery.isLoading || authLoading || permissionsLoading;
  const initialDashboardLoading = loading && environments.length === 0;
  const filtersLoading = environmentsQuery.isLoading && labelKeys.length === 0;
  const environmentsRefreshing =
    !initialDashboardLoading &&
    (environmentsQuery.isFetching ||
      proxyRoutesQuery.isFetching ||
      healthQuery.isFetching ||
      serviceQueriesFetching ||
      authLoading ||
      permissionsLoading);
  const diagnosticsInitialLoading = diagnosticsQuery.isLoading && !diagnosticsQuery.data;
  const diagnosticsRefreshing = !diagnosticsInitialLoading && diagnosticsQuery.isFetching;
  const diagnosticsUnavailableError =
    diagnosticsQuery.error && !isAbortError(diagnosticsQuery.error) ? diagnosticsQuery.error : null;
  const hasActiveFilters =
    debouncedSearch.trim() !== '' ||
    debouncedLabelFilterInput.trim() !== '' ||
    selectedLabelKeys.length > 0 ||
    proxyRouteFilter !== 'all' ||
    statusFilter !== 'all';
  const hasFilterErrors = parsedManualFilters.errors.length > 0;
  const environmentsError =
    environmentsQuery.error instanceof Error ? environmentsQuery.error : null;
  const blockingApiError = environments.length === 0 ? environmentsError : null;
  const kubernetesUnavailable =
    !blockingApiError &&
    !diagnosticsInitialLoading &&
    diagnosticsQuery.data?.kubernetes.enabled === true &&
    diagnosticsQuery.data.kubernetes.available === false;
  const rbacNoAccessState = rbacEmptyStateMessage(environments.length, enriched.length);
  const rbacDebugEnabled = process.env.NEXT_PUBLIC_RBAC_DEBUG === 'true' || authDisabled;
  const showRBACTroubleshooting = shouldShowAdminRBACTroubleshooting(
    permissions,
    rbacDebugEnabled || isAdmin,
  );

  const resetFilters = () => {
    setSearch('');
    setLabelFilterInput('');
    setSelectedLabelKeys([]);
    setProxyRouteFilter('all');
    setStatusFilter('all');
    setPage(1);
  };

  const retryEnvironmentLoad = () => {
    void environmentsQuery.refetch();
    void proxyRoutesQuery.refetch();
    void healthQuery.refetch();
    void diagnosticsQuery.refetch();
  };

  const removeManualFilter = (filter: LabelFilter) => {
    const target = filter.value === undefined ? filter.key : `${filter.key}=${filter.value}`;
    const next = labelFilterInput
      .split(',')
      .map((token) => token.trim())
      .filter((token) => token && token !== target)
      .join(', ');
    setLabelFilterInput(next);
    setPage(1);
  };

  const toggleLabelKey = (key: string) => {
    setPage(1);
    setSelectedLabelKeys((current) => {
      if (current.includes(key)) {
        return current.filter((item) => item !== key);
      }
      return [...current, key];
    });
  };

  const handleSearchChange = (event: ChangeEvent<HTMLInputElement>) => {
    setPage(1);
    setSearch(event.target.value);
  };

  const handleFilterChange = (event: ChangeEvent<HTMLInputElement>) => {
    setPage(1);
    setLabelFilterInput(event.target.value);
  };

  const handleSearchKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Escape' && search) {
      setSearch('');
      setPage(1);
    }
  };

  const handleLabelFilterKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Escape' && labelFilterInput) {
      setLabelFilterInput('');
      setPage(1);
    }
  };

  const handleSortChange = (event: ChangeEvent<HTMLSelectElement>) => {
    setSortBy(event.target.value as SortOption);
    setPage(1);
  };

  const handlePageSizeChange = (event: ChangeEvent<HTMLSelectElement>) => {
    setPageSize(Number(event.target.value));
    setPage(1);
  };

  const handleProxyFilterChange = (event: ChangeEvent<HTMLSelectElement>) => {
    setProxyRouteFilter(event.target.value as ProxyRouteFilter);
    setPage(1);
  };

  const handleStatusFilterChange = (event: ChangeEvent<HTMLSelectElement>) => {
    setStatusFilter(event.target.value as StatusFilter);
    setPage(1);
  };

  const handleViewModeChange = (mode: ViewMode) => {
    setViewMode(mode);
  };

  return (
    <ProtectedRoute>
      <PlatformShell
        title="Environment Portal"
        eyebrow="Operational dashboard"
        description="Realtime environments and discovered services overview."
      >
        <section className="rounded-xl border border-slate-800 bg-slate-900/70 p-4 md:p-6">
          {filtersLoading ? (
            <FilterSkeleton />
          ) : (
            <>
              <div className="grid gap-3 md:grid-cols-2">
                <label className="flex flex-col gap-1">
                  <span className="text-xs font-semibold text-slate-300">Search environments</span>
                  <input
                    value={search}
                    onChange={handleSearchChange}
                    onKeyDown={handleSearchKeyDown}
                    placeholder="Search by name or namespace"
                    aria-label="Search environments by name or namespace"
                    className="rounded-md border border-slate-700 bg-slate-950 px-3 py-2 outline-none focus:border-indigo-500"
                  />
                </label>
                <label className="flex flex-col gap-1">
                  <span className="text-xs font-semibold text-slate-300">
                    Labels (key or key=value, comma-separated)
                  </span>
                  <input
                    value={labelFilterInput}
                    onChange={handleFilterChange}
                    onKeyDown={handleLabelFilterKeyDown}
                    placeholder="team=platform, env=stg"
                    aria-label="Filter environments by labels"
                    className="rounded-md border border-slate-700 bg-slate-950 px-3 py-2 outline-none focus:border-indigo-500"
                  />
                </label>
              </div>

              {hasFilterErrors ? (
                <div className="mt-3 rounded-md border border-yellow-700 bg-yellow-950/30 px-3 py-2 text-sm text-yellow-100">
                  {parsedManualFilters.errors.map((error) => (
                    <p key={error}>{error}</p>
                  ))}
                </div>
              ) : null}

              <div className="mt-3 flex min-h-7 flex-wrap gap-2">
                {labelKeys.length === 0 && environments.length > 0 ? (
                  <span className="text-xs text-slate-500">No label keys discovered</span>
                ) : null}
                {labelKeys.map((key) => (
                  <button
                    key={key}
                    onClick={() => toggleLabelKey(key)}
                    aria-pressed={selectedLabelKeys.includes(key)}
                    aria-label={`${selectedLabelKeys.includes(key) ? 'Remove' : 'Add'} label key filter ${key}`}
                    className={`rounded-full border px-3 py-1 text-xs ${
                      selectedLabelKeys.includes(key)
                        ? 'border-indigo-400 bg-indigo-950 text-indigo-100'
                        : 'border-slate-700 text-slate-300'
                    }`}
                    type="button"
                  >
                    {key}
                  </button>
                ))}
              </div>

              {hasActiveFilters ? (
                <div className="mt-4 flex flex-wrap items-center gap-2 text-xs">
                  <span className="text-slate-400">Active filters:</span>
                  {debouncedSearch.trim() ? (
                    <button
                      type="button"
                      onClick={() => setSearch('')}
                      aria-label="Remove environment search filter"
                      className="rounded-full border border-slate-700 bg-slate-950 px-3 py-1 text-slate-200"
                    >
                      Search: {debouncedSearch.trim()} x
                    </button>
                  ) : null}
                  {parsedManualFilters.filters.map((filter) => (
                    <button
                      key={`manual-${filter.key}-${filter.value || ''}`}
                      type="button"
                      onClick={() => removeManualFilter(filter)}
                      aria-label={`Remove label filter ${filter.value === undefined ? filter.key : `${filter.key}=${filter.value}`}`}
                      className="rounded-full border border-slate-700 bg-slate-950 px-3 py-1 text-slate-200"
                    >
                      Label:{' '}
                      {filter.value === undefined ? filter.key : `${filter.key}=${filter.value}`} x
                    </button>
                  ))}
                  {selectedLabelKeys.map((key) => (
                    <button
                      key={`selected-${key}`}
                      type="button"
                      onClick={() => toggleLabelKey(key)}
                      aria-label={`Remove label key filter ${key}`}
                      className="rounded-full border border-indigo-500 bg-indigo-950 px-3 py-1 text-indigo-100"
                    >
                      Label key: {key} x
                    </button>
                  ))}
                  {proxyRouteFilter !== 'all' ? (
                    <button
                      type="button"
                      onClick={() => setProxyRouteFilter('all')}
                      aria-label="Remove proxy filter"
                      className="rounded-full border border-slate-700 bg-slate-950 px-3 py-1 text-slate-200"
                    >
                      Proxy: {proxyFilterLabel(proxyRouteFilter)} x
                    </button>
                  ) : null}
                  {statusFilter !== 'all' ? (
                    <button
                      type="button"
                      onClick={() => setStatusFilter('all')}
                      aria-label="Remove status filter"
                      className="rounded-full border border-slate-700 bg-slate-950 px-3 py-1 text-slate-200"
                    >
                      Status: {statusFilterLabel(statusFilter)} x
                    </button>
                  ) : null}
                  <button
                    type="button"
                    onClick={resetFilters}
                    aria-label="Clear all environment filters"
                    className="rounded-full border border-slate-600 px-3 py-1 text-slate-300 hover:border-slate-400"
                  >
                    Clear all
                  </button>
                </div>
              ) : null}
            </>
          )}
        </section>

        {diagnosticsUnavailableError ? (
          <StatusBanner
            title="Discovery diagnostics unavailable"
            message={`${diagnosticsFailureMessage(diagnosticsUnavailableError)} You can continue using this page while it retries.`}
            action={{ label: 'Retry diagnostics', onClick: () => void diagnosticsQuery.refetch() }}
          />
        ) : null}

        <div className="scroll-mt-28" id="admin-ui">
          <span className="scroll-mt-28" id="databases" />
          <span className="scroll-mt-28" id="queues" />
          <span className="scroll-mt-28" id="logs" />
          <span className="scroll-mt-28" id="settings" />
          <DiscoveryDiagnosticsWidget
            diagnostics={diagnosticsQuery.data}
            uiRefreshedAt={diagnosticsQuery.dataUpdatedAt}
            loading={diagnosticsInitialLoading}
            refreshing={diagnosticsRefreshing}
            error={diagnosticsQuery.error}
            onRetry={() => void diagnosticsQuery.refetch()}
            authStatus={authStatus}
            authDisabled={authDisabled}
            authUser={authUser?.email}
          />
        </div>

        <section className="rounded-xl border border-slate-800 bg-slate-900/70 p-4 md:p-6">
          <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
            <div className="flex flex-wrap items-center gap-3">
              <h2 className="text-lg font-medium">Environments</h2>
              <RefreshIndicator visible={environmentsRefreshing} />
            </div>
            <div className="flex flex-wrap items-center gap-3 text-sm">
              <div className="flex rounded-md border border-slate-700 bg-slate-950 p-1">
                {VIEW_MODE_OPTIONS.map((mode) => (
                  <Button
                    key={mode}
                    type="button"
                    size="sm"
                    variant={viewMode === mode ? 'primary' : 'ghost'}
                    onClick={() => handleViewModeChange(mode)}
                    aria-pressed={viewMode === mode}
                    className="h-7 capitalize"
                  >
                    {mode}
                  </Button>
                ))}
              </div>
              <Button
                type="button"
                size="sm"
                variant={groupView ? 'primary' : 'ghost'}
                onClick={() => {
                  setGroupView((v) => {
                    const next = !v;
                    localStorage.setItem('gateway-group-view', String(next));
                    return next;
                  });
                  setPage(1);
                }}
                aria-pressed={groupView}
                className="h-7"
                title={`Group namespaces by "${GROUP_SEPARATOR}" prefix`}
              >
                Group
              </Button>
              <label className="flex items-center gap-2">
                <span className="text-slate-400">Sort:</span>
                <select
                  value={sortBy}
                  onChange={handleSortChange}
                  className="rounded-md border border-slate-700 bg-slate-950 px-2 py-1"
                >
                  <option value="proxy-desc">Proxy routes (first)</option>
                  <option value="proxy-asc">Proxy routes (last)</option>
                  <option value="name">Name</option>
                </select>
              </label>
              <label className="flex items-center gap-2">
                <span className="text-slate-400">Proxy:</span>
                <select
                  value={proxyRouteFilter}
                  onChange={handleProxyFilterChange}
                  className="rounded-md border border-slate-700 bg-slate-950 px-2 py-1"
                >
                  <option value="all">All</option>
                  <option value="with">With proxy routes</option>
                  <option value="without">Without proxy routes</option>
                </select>
              </label>
              <label className="flex items-center gap-2">
                <span className="text-slate-400">Status:</span>
                <select
                  value={statusFilter}
                  onChange={handleStatusFilterChange}
                  className="rounded-md border border-slate-700 bg-slate-950 px-2 py-1"
                  aria-label="Filter environments by status"
                >
                  {STATUS_FILTER_OPTIONS.map((value) => (
                    <option key={value} value={value}>
                      {statusFilterLabel(value)}
                    </option>
                  ))}
                </select>
              </label>
              <span className="text-slate-400">Rows:</span>
              <select
                value={pageSize}
                onChange={handlePageSizeChange}
                className="rounded-md border border-slate-700 bg-slate-950 px-2 py-1"
              >
                {PAGE_SIZE_OPTIONS.map((value) => (
                  <option key={value} value={value}>
                    {value}
                  </option>
                ))}
              </select>
            </div>
          </div>

          {initialDashboardLoading ? (
            <EnvironmentCardsSkeleton rows={Math.min(pageSize, 5)} />
          ) : blockingApiError ? (
            <EmptyState
              title="Environment API is unavailable"
              message={
                blockingApiError.message ||
                'The gateway could not load discovered environments. Check backend logs or retry the request.'
              }
              guidance="The frontend reached the dashboard, but the environments API failed before returning data. This is usually a gateway/API issue rather than a filter or RBAC issue."
              actions={[
                { label: 'Retry', onClick: retryEnvironmentLoad },
                { label: 'View diagnostics', href: '#discovery-diagnostics', variant: 'secondary' },
              ]}
            />
          ) : kubernetesUnavailable ? (
            <EmptyState
              title="Kubernetes discovery is unavailable"
              message={
                diagnosticsQuery.data?.kubernetes.error ||
                'The gateway cannot currently reach the Kubernetes API, so environments cannot be discovered.'
              }
              guidance="Check the Kubernetes connectivity indicator above, gateway service account permissions, cluster networking, and API server availability."
              actions={[
                { label: 'Retry discovery', onClick: retryEnvironmentLoad },
                { label: 'View diagnostics', href: '#discovery-diagnostics', variant: 'secondary' },
              ]}
            />
          ) : environments.length === 0 ? (
            <EnvironmentDiscoveryOnboarding onRefresh={retryEnvironmentLoad} />
          ) : enriched.length === 0 ? (
            <div>
              <EmptyState
                title={rbacNoAccessState.title}
                message={rbacNoAccessState.message}
                guidance={rbacNoAccessState.guidance}
                actions={[
                  { label: 'Refresh permissions', onClick: retryEnvironmentLoad },
                  {
                    label: 'View diagnostics',
                    href: '#discovery-diagnostics',
                    variant: 'secondary',
                  },
                  ...(showRBACTroubleshooting
                    ? [
                        {
                          label: 'RBAC / teams config',
                          href: '/settings#rbac',
                          variant: 'secondary' as const,
                        },
                      ]
                    : []),
                ]}
              />
              <RBACTroubleshootingPanel
                permissions={permissions}
                visible={showRBACTroubleshooting}
              />
            </div>
          ) : filtered.length === 0 ? (
            <EmptyState
              title="No environments match these filters"
              message={
                hasFilterErrors
                  ? 'Fix the invalid label filter above or reset filters to see available environments.'
                  : 'The current search, label, proxy, or status filter combination hides every visible environment.'
              }
              guidance="The environment list is loaded and accessible; only the active dashboard filters are hiding the rows."
              actions={[
                { label: 'Clear filters', onClick: resetFilters },
                { label: 'View diagnostics', href: '#discovery-diagnostics', variant: 'secondary' },
              ]}
            />
          ) : groupView ? (
            <div className="space-y-3">
              {groupEnvironments(filtered, GROUP_SEPARATOR).map((group) => (
                <EnvironmentGroupCard key={group.name} group={group} mode={viewMode} />
              ))}
            </div>
          ) : (
            <div className="space-y-3">
              {paged.map((env) => (
                <EnvironmentCard key={env.name} env={env} mode={viewMode} />
              ))}
            </div>
          )}

          {!groupView ? (
            <div className="mt-4 flex flex-col items-center justify-between gap-3 md:flex-row">
              <p className="text-xs text-slate-400">
                {filtered.length === 0
                  ? 'No results'
                  : `Showing ${(safePage - 1) * pageSize + 1}-${Math.min(safePage * pageSize, filtered.length)} of ${filtered.length}`}
              </p>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  className="rounded border border-slate-700 px-2 py-1 disabled:opacity-40"
                  disabled={safePage <= 1}
                  onClick={() => setPage((current) => current - 1)}
                >
                  Prev
                </button>
                <span className="text-sm">
                  Page {safePage}/{totalPages}
                </span>
                <button
                  type="button"
                  className="rounded border border-slate-700 px-2 py-1 disabled:opacity-40"
                  disabled={safePage >= totalPages}
                  onClick={() => setPage((current) => current + 1)}
                >
                  Next
                </button>
              </div>
            </div>
          ) : (
            <div className="mt-4">
              <p className="text-xs text-slate-400">
                {filtered.length === 0
                  ? 'No results'
                  : `${filtered.length} namespace${filtered.length !== 1 ? 's' : ''} in ${groupEnvironments(filtered, GROUP_SEPARATOR).length} group${groupEnvironments(filtered, GROUP_SEPARATOR).length !== 1 ? 's' : ''}`}
              </p>
            </div>
          )}
        </section>

        {environmentsError && environments.length > 0 ? (
          <p className="rounded border border-yellow-700 bg-yellow-950/30 px-3 py-2 text-sm text-yellow-100">
            Environment refresh failed; showing cached data: {environmentsError.message}
          </p>
        ) : null}

        {proxyRoutesQuery.isError ? (
          <p className="rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
            Failed to load proxy routes:{' '}
            {proxyRoutesQuery.error instanceof Error
              ? proxyRoutesQuery.error.message
              : 'Unknown error'}
          </p>
        ) : null}

        {healthQuery.isError ? (
          <p className="rounded border border-red-700 bg-red-900/20 px-3 py-2 text-sm text-red-300">
            Failed to load environment health:{' '}
            {healthQuery.error instanceof Error ? healthQuery.error.message : 'Unknown error'}
          </p>
        ) : null}
      </PlatformShell>
    </ProtectedRoute>
  );
}
