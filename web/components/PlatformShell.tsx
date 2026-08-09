import Link from 'next/link';
import { useRouter } from 'next/router';
import { type ReactNode, useEffect, useMemo, useState } from 'react';
import { useAuth } from '../lib/auth';
import {
  useAdminUIInventory,
  useDatabaseInventory,
  useEnvironments,
  useQueueInventory,
} from '../lib/environmentHooks';
import {
  useOperationalStatusPolling,
  type HealthPollingCounters,
  type PortalHealthState,
} from '../lib/healthPolling';
import { useRealtime } from '../lib/realtime';
import { activeNavigationSection, platformNavigation } from '../lib/navigation.mjs';
import type { OperationalStatus } from '../types/environment';
import { Badge, Button, Skeleton } from './ui';
import { zIndex } from './zIndex';

type PlatformShellProps = {
  children: ReactNode;
  title: string;
  eyebrow?: string;
  description?: string;
  actions?: ReactNode;
};

type NavigationItem = {
  label: string;
  href: string;
  section: string;
  count?: number;
};

const sidebarStorageKey = 'environment-portal:sidebar-collapsed';

type StatusTone = 'ok' | 'warning' | 'error' | 'muted';

function initials(name?: string, email?: string): string {
  const source = name || email || 'User';
  return source
    .split(/[.\s@_-]+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part.charAt(0).toUpperCase())
    .join('');
}

function statusToneClass(tone: StatusTone): string {
  if (tone === 'ok') {
    return 'border-status-ok bg-status-ok-dim/40 text-status-ok';
  }
  if (tone === 'warning') {
    return 'border-status-warning bg-status-warning-dim/40 text-status-warning';
  }
  if (tone === 'error') {
    return 'border-status-error bg-status-error-dim/40 text-status-error';
  }
  return 'border-surface-border bg-surface-card/80 text-content-secondary';
}

function statusDotClass(tone: StatusTone): string {
  if (tone === 'ok') {
    return 'bg-status-ok';
  }
  if (tone === 'warning') {
    return 'bg-status-warning';
  }
  if (tone === 'error') {
    return 'bg-status-error';
  }
  return 'bg-status-neutral';
}

export const knownProviders: Record<string, string> = {
  google: 'Google',
  gitlab: 'GitLab',
  github: 'GitHub',
  microsoft: 'Microsoft',
  azure: 'Microsoft',
  azuread: 'Microsoft',
  okta: 'Okta',
};

export function providerLabel(provider?: string): string {
  if (!provider || provider === 'disabled') {
    return 'disabled';
  }
  const known = knownProviders[provider.toLowerCase()];
  if (known) {
    return known;
  }
  try {
    return new URL(provider).hostname.replace(/^www\./, '');
  } catch {
    return provider;
  }
}

function OperationalStatusItem({
  label,
  value,
  tone,
  detail,
}: {
  label: string;
  value: string | number;
  tone: StatusTone;
  detail?: string;
}) {
  return (
    <div
      className={`inline-flex min-h-9 items-center gap-2 rounded-md border px-2.5 py-1.5 ${statusToneClass(tone)}`}
    >
      <span className={`h-2 w-2 shrink-0 rounded-full ${statusDotClass(tone)}`} />
      <span className="min-w-0">
        <span className="block text-[10px] uppercase tracking-[0.14em] opacity-70">{label}</span>
        <span
          className="block max-w-36 truncate text-xs font-medium"
          title={detail || String(value)}
        >
          {value}
        </span>
      </span>
    </div>
  );
}

function OperationalStatusBar({
  status,
  loading,
  refreshing,
  error,
  authDisabled,
  userProviderDisplay,
  liveStatus,
  liveLastEventAt,
  healthState,
  intervalMs,
  counters,
  onRetry,
}: {
  status: OperationalStatus | undefined;
  loading: boolean;
  refreshing: boolean;
  error: unknown;
  authDisabled: boolean;
  userProviderDisplay?: string;
  liveStatus: 'connecting' | 'connected' | 'disconnected' | 'error';
  liveLastEventAt: number | null;
  healthState: PortalHealthState;
  intervalMs: number;
  counters: HealthPollingCounters;
  onRetry: () => void;
}) {
  if (loading && !status) {
    return (
      <div className="border-b border-surface-border bg-surface/90 px-4 py-2 md:px-8">
        <div className="mx-auto flex max-w-7xl gap-2 overflow-hidden">
          {[0, 1, 2, 3, 4, 5].map((item) => (
            <Skeleton key={item} className="h-9 w-32 shrink-0" />
          ))}
        </div>
      </div>
    );
  }

  const kubernetesTone: StatusTone = status?.kubernetes.available
    ? 'ok'
    : status?.kubernetes.enabled
      ? 'error'
      : 'warning';
  const authTone: StatusTone =
    authDisabled || status?.auth.status === 'disabled'
      ? 'warning'
      : status?.auth.status === 'ok'
        ? 'ok'
        : 'error';
  const sessionTone: StatusTone = (status?.sessions.active || 0) > 0 ? 'ok' : 'muted';
  const websocketTone: StatusTone = (status?.websockets.active || 0) > 0 ? 'ok' : 'muted';
  const routeTone: StatusTone = (status?.proxyRoutes.active || 0) > 0 ? 'ok' : 'warning';
  const environmentTone: StatusTone = (status?.environments.count || 0) > 0 ? 'ok' : 'warning';
  const liveTone: StatusTone =
    liveStatus === 'connected' ? 'ok' : liveStatus === 'error' ? 'warning' : 'muted';
  const liveLabel =
    liveStatus === 'connected' && liveLastEventAt
      ? `${Math.max(0, Math.floor((Date.now() - liveLastEventAt) / 1000))}s`
      : liveStatus;
  const healthTone: StatusTone =
    healthState === 'healthy' ? 'ok' : healthState === 'degraded' ? 'warning' : 'error';

  return (
    <div className="border-b border-surface-border bg-surface/90 px-4 py-2 md:px-8">
      <div className="mx-auto flex max-w-7xl items-center gap-2 overflow-x-auto">
        <OperationalStatusItem
          label="Portal health"
          value={healthState}
          tone={healthTone}
          detail={`interval=${Math.round(intervalMs / 1000)}s requested=${counters.requested} ok=${counters.succeeded} failed=${counters.failed} aborted=${counters.aborted}`}
        />
        <OperationalStatusItem
          label="Kubernetes"
          value={status?.kubernetes.status || 'unknown'}
          tone={error ? 'error' : kubernetesTone}
          detail={status?.kubernetes.error || status?.kubernetes.serverVersion}
        />
        <OperationalStatusItem
          label="Sessions"
          value={status?.sessions.active ?? 0}
          tone={sessionTone}
          detail={`mysql=${status?.sessions.mysql ?? 0}, mongo=${status?.sessions.mongo ?? 0}`}
        />
        <OperationalStatusItem
          label="Environments"
          value={status?.environments.count ?? 0}
          tone={environmentTone}
        />
        <OperationalStatusItem
          label="Proxy routes"
          value={status?.proxyRoutes.active ?? 0}
          tone={routeTone}
        />
        <OperationalStatusItem
          label="Websockets"
          value={status?.websockets.active ?? 0}
          tone={websocketTone}
        />
        <OperationalStatusItem
          label="Auth"
          value={userProviderDisplay ?? providerLabel(status?.auth.provider)}
          tone={authTone}
          detail={
            status?.auth.enabled
              ? (userProviderDisplay ?? status.auth.provider)
              : 'authentication disabled'
          }
        />
        <OperationalStatusItem
          label="Live"
          value={liveLabel}
          tone={liveTone}
          detail="Realtime dashboard stream"
        />
        {refreshing ? (
          <Badge tone="brand" className="ml-auto shrink-0">
            updating
          </Badge>
        ) : null}
        {error ? (
          <button
            type="button"
            onClick={onRetry}
            className="shrink-0 rounded-md border border-status-error bg-status-error-dim/60 px-2.5 py-1.5 text-xs font-medium text-status-error hover:border-status-error"
          >
            status API error
          </button>
        ) : null}
      </div>
    </div>
  );
}

export function PlatformShell({
  children,
  title,
  eyebrow = 'Environment Portal',
  description,
  actions,
}: PlatformShellProps) {
  const router = useRouter();
  const { authDisabled, error, logout, status, user } = useAuth();
  const environmentsQuery = useEnvironments();
  const environments = useMemo(() => environmentsQuery.data ?? [], [environmentsQuery.data]);
  const adminUIInventoryQuery = useAdminUIInventory();
  const databaseInventoryQuery = useDatabaseInventory();
  const queueInventoryQuery = useQueueInventory();
  const operationalStatusQuery = useOperationalStatusPolling();
  const realtime = useRealtime();
  const [collapsed, setCollapsed] = useState(false);
  const [mobileOpen, setMobileOpen] = useState(false);
  const [quickSearch, setQuickSearch] = useState('');

  useEffect(() => {
    const stored = window.localStorage.getItem(sidebarStorageKey);
    setCollapsed(stored === 'true');
  }, []);

  useEffect(() => {
    const closeTransientNavigation = () => {
      setMobileOpen(false);
      setQuickSearch('');
    };

    router.events.on('routeChangeStart', closeTransientNavigation);
    router.events.on('hashChangeStart', closeTransientNavigation);

    return () => {
      router.events.off('routeChangeStart', closeTransientNavigation);
      router.events.off('hashChangeStart', closeTransientNavigation);
    };
  }, [router.events]);

  useEffect(() => {
    if (!mobileOpen) {
      return undefined;
    }

    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMobileOpen(false);
      }
    };

    window.addEventListener('keydown', onKeyDown);

    return () => {
      window.removeEventListener('keydown', onKeyDown);
      document.body.style.overflow = previousOverflow;
    };
  }, [mobileOpen]);

  const filteredQuickSearch = quickSearch.trim().toLowerCase();
  const quickSearchResults = useMemo(() => {
    if (!filteredQuickSearch) {
      return [];
    }

    return environments
      .filter((environment) => environment.name.toLowerCase().includes(filteredQuickSearch))
      .slice(0, 6);
  }, [environments, filteredQuickSearch]);

  const active = activeNavigationSection(router.asPath);
  const navigation: NavigationItem[] = platformNavigation.map((item) => ({
    ...item,
    count:
      item.section === 'environments'
        ? // Use the operational-status count which applies the fallback grouper
          // (separator "-") even when grouping is not explicitly configured.
          // This matches the "4" shown in the overview rather than the raw
          // namespace count that environments.length would give.
          (operationalStatusQuery.data?.environments?.count ?? environments.length)
        : item.section === 'admin-ui'
          ? adminUIInventoryQuery.data?.length || 0
          : item.section === 'databases'
            ? databaseInventoryQuery.data?.length || 0
            : item.section === 'queues'
              ? queueInventoryQuery.data?.length || 0
              : undefined,
  }));

  const sidebarClassName = collapsed ? 'w-sidebar-collapsed' : 'w-sidebar';
  const setSidebarCollapsed = (value: boolean) => {
    setCollapsed(value);
    window.localStorage.setItem(sidebarStorageKey, String(value));
  };

  const sidebar = (
    <aside
      className={`flex h-full flex-col overflow-hidden border-r border-surface-border bg-surface text-content-primary shadow-2xl shadow-black/30 ${sidebarClassName}`}
    >
      <div className="flex h-16 items-center justify-between border-b border-surface-border px-4">
        <Link href="/" className="flex min-w-0 items-center gap-3">
          <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-card border border-brand bg-brand-muted text-sm font-semibold text-brand-text">
            EP
          </span>
          {!collapsed ? (
            <span className="min-w-0">
              <span className="block truncate text-sm font-semibold">Environment Portal</span>
              <span className="block truncate text-xs text-content-muted">Admin gateway</span>
            </span>
          ) : null}
        </Link>
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="hidden lg:inline-flex"
          onClick={() => setSidebarCollapsed(!collapsed)}
          aria-label={collapsed ? 'Expand navigation sidebar' : 'Collapse navigation sidebar'}
        >
          {collapsed ? '>' : '<'}
        </Button>
      </div>

      <div className="border-b border-surface-border p-4">
        {collapsed ? (
          <Button
            type="button"
            onClick={() => setSidebarCollapsed(false)}
            variant="ghost"
            size="sm"
            className="h-9 w-9"
            aria-label="Open quick search"
          >
            /
          </Button>
        ) : (
          <div className="relative">
            <label className="sr-only" htmlFor="platform-quick-search">
              Quick search environments
            </label>
            <input
              id="platform-quick-search"
              value={quickSearch}
              onChange={(event) => setQuickSearch(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === 'Escape') {
                  setQuickSearch('');
                  return;
                }

                if (event.key === 'Enter' && quickSearchResults[0]) {
                  void router.push(`/env/${encodeURIComponent(quickSearchResults[0].name)}`);
                  setQuickSearch('');
                  setMobileOpen(false);
                }
              }}
              placeholder="Quick search env"
              className="w-full rounded-md border border-surface-border bg-surface-input px-3 py-2 text-sm text-content-primary outline-none focus:border-brand"
            />
            {quickSearchResults.length > 0 ? (
              <div className="absolute left-0 right-0 z-30 mt-2 overflow-hidden rounded-card border border-surface-border bg-surface shadow-xl shadow-black/40">
                {quickSearchResults.map((environment) => (
                  <Link
                    key={environment.name}
                    href={`/env/${encodeURIComponent(environment.name)}`}
                    onClick={() => {
                      setQuickSearch('');
                      setMobileOpen(false);
                    }}
                    className="block truncate px-3 py-2 text-sm text-content-primary hover:bg-surface-hover"
                  >
                    {environment.name}
                  </Link>
                ))}
              </div>
            ) : null}
          </div>
        )}
      </div>

      <nav className="flex-1 space-y-1 overflow-y-auto p-3" aria-label="Platform navigation">
        {navigation.map((item) => {
          const isActive = item.section === active;
          return (
            <Link
              key={item.section}
              href={item.href}
              data-nav-section={item.section}
              onClick={() => setMobileOpen(false)}
              className={`flex min-h-10 items-center gap-3 rounded-md border px-3 py-2 text-sm transition ${
                isActive
                  ? 'border-brand bg-brand-muted/70 text-brand-text'
                  : 'border-transparent text-content-secondary hover:border-surface-border hover:bg-surface-hover'
              }`}
              aria-current={isActive ? 'page' : undefined}
            >
              <span className="flex h-6 w-6 shrink-0 items-center justify-center rounded border border-surface-border bg-surface-input text-[11px] text-content-secondary">
                {item.label.charAt(0)}
              </span>
              {!collapsed ? (
                <>
                  <span className="min-w-0 flex-1 truncate">{item.label}</span>
                  {typeof item.count === 'number' ? (
                    <Badge tone="muted" className="px-2 py-0 text-content-secondary">
                      {item.count}
                    </Badge>
                  ) : null}
                </>
              ) : null}
            </Link>
          );
        })}
      </nav>

      <div className="border-t border-surface-border p-4">
        <div className={`flex items-center gap-3 ${collapsed ? 'justify-center' : ''}`}>
          {user?.avatar ? (
            /* eslint-disable-next-line @next/next/no-img-element */
            <img src={user.avatar} alt={`${user.name} avatar`} className="h-9 w-9 rounded-full" />
          ) : (
            <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full border border-surface-border bg-surface-input text-xs font-semibold text-content-primary">
              {initials(user?.name, user?.email)}
            </span>
          )}
          {!collapsed ? (
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm font-medium text-content-primary">
                {user?.name || 'Signed in user'}
              </p>
              <p className="truncate text-xs text-content-muted">{user?.email || 'No email'}</p>
            </div>
          ) : null}
        </div>
        {!collapsed ? (
          <div className="mt-3 space-y-2">
            {authDisabled ? (
              <Badge tone="warning" className="w-full justify-center rounded-md">
                Authentication disabled
              </Badge>
            ) : (
              <Button
                type="button"
                disabled={status === 'loading'}
                onClick={async () => {
                  try {
                    await logout();
                  } catch {
                    // auth state already exposes the error below
                  }
                }}
                variant="secondary"
                className="w-full"
              >
                Logout
              </Button>
            )}
            {error ? <p className="text-xs text-status-error">{error}</p> : null}
          </div>
        ) : null}
      </div>
    </aside>
  );

  return (
    <div className="relative isolate min-h-screen overflow-x-hidden bg-surface text-content-primary">
      <div
        className="hidden lg:fixed lg:inset-y-0 lg:left-0 lg:block"
        style={{ zIndex: zIndex.sidebar }}
      >
        {sidebar}
      </div>

      {mobileOpen ? (
        <div
          className="fixed inset-0 lg:hidden"
          data-envportal-overlay="mobile-sidebar"
          style={{ zIndex: zIndex.overlay }}
        >
          <button
            type="button"
            className="absolute inset-0 bg-black/60"
            aria-label="Close navigation"
            onClick={() => setMobileOpen(false)}
          />
          <div className="absolute inset-y-0 left-0 z-10">{sidebar}</div>
        </div>
      ) : null}

      <div
        className={`relative z-0 min-h-screen ${
          collapsed ? 'lg:pl-sidebar-collapsed' : 'lg:pl-sidebar'
        }`}
      >
        <div className="sticky top-0 bg-surface" style={{ zIndex: zIndex.header }}>
          <header className="border-b border-surface-border bg-surface px-4 py-3 md:px-8">
            <div className="mx-auto flex max-w-7xl items-center justify-between gap-4">
              <div className="flex min-w-0 items-center gap-3">
                <Button
                  type="button"
                  variant="secondary"
                  size="sm"
                  className="lg:hidden"
                  onClick={() => {
                    setCollapsed(false);
                    setMobileOpen(true);
                  }}
                  aria-label="Open navigation"
                >
                  Menu
                </Button>
                <div className="min-w-0">
                  <p className="truncate text-xs uppercase tracking-[0.2em] text-content-muted">
                    {eyebrow}
                  </p>
                  <h1 className="truncate text-xl font-semibold md:text-2xl">{title}</h1>
                  {description ? (
                    <p className="mt-1 truncate text-sm text-content-secondary">{description}</p>
                  ) : null}
                </div>
              </div>
              {actions ? <div className="flex shrink-0 items-center gap-2">{actions}</div> : null}
            </div>
          </header>
          <OperationalStatusBar
            status={operationalStatusQuery.data}
            loading={operationalStatusQuery.isLoading}
            refreshing={operationalStatusQuery.isFetching && !operationalStatusQuery.isLoading}
            error={operationalStatusQuery.error}
            authDisabled={authDisabled}
            userProviderDisplay={user?.provider?.display}
            liveStatus={realtime.status}
            liveLastEventAt={realtime.lastEventAt}
            healthState={operationalStatusQuery.healthState}
            intervalMs={operationalStatusQuery.intervalMs}
            counters={operationalStatusQuery.counters}
            onRetry={operationalStatusQuery.refetch}
          />
        </div>

        <main className="relative z-0 px-4 py-6 md:px-8">
          <div className="mx-auto max-w-7xl space-y-6">{children}</div>
        </main>
      </div>
    </div>
  );
}
