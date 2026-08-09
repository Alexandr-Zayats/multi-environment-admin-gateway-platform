import Link from 'next/link';
import { useMemo, useState } from 'react';
import { ErrorBanner } from '../components/ErrorBanner';
import { PlatformShell } from '../components/PlatformShell';
import { ProtectedRoute } from '../components/ProtectedRoute';
import {
  Badge,
  Card,
  CardBody,
  CardDescription,
  CardHeader,
  CardTitle,
  EmptyState,
  Skeleton,
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../components/ui';
import { useAuth } from '../lib/auth';
import { useDatabaseInventory } from '../lib/environmentHooks';
import {
  isApiError,
  launchMongoDBConsole,
  launchMySQLConsole,
  launchPostgreSQLConsole,
  launchRedisConsole,
} from '../lib/api';
import { openLaunchedConsole, type ConsoleLauncher, type LaunchStatus } from '../lib/consoleUtils';

const consoleLaunchers: Record<string, ConsoleLauncher> = {
  mysql: launchMySQLConsole,
  mongodb: launchMongoDBConsole,
  redis: launchRedisConsole,
  postgresql: launchPostgreSQLConsole,
};

function launchErrorMessage(error: unknown): string {
  if (isApiError(error)) {
    if (typeof error.body === 'string' && error.body.trim()) {
      return error.body;
    }
    if (error.body && typeof error.body === 'object' && 'error' in error.body) {
      const candidate = (error.body as { error?: unknown }).error;
      if (typeof candidate === 'string') {
        return candidate;
      }
    }
    if (error.body && typeof error.body === 'object' && 'hint' in error.body) {
      const candidate = (error.body as { hint?: unknown }).hint;
      if (typeof candidate === 'string') {
        return candidate;
      }
    }
  }
  if (error instanceof Error) {
    return error.message;
  }
  return 'Failed to open console';
}

export default function DatabasesPage() {
  const inventoryQuery = useDatabaseInventory();
  const { canUseTool } = useAuth();
  const services = useMemo(() => inventoryQuery.data || [], [inventoryQuery.data]);
  const [launchingTool, setLaunchingTool] = useState('');
  const [launchError, setLaunchError] = useState('');
  const [launchStatus, setLaunchStatus] = useState<LaunchStatus>(null);
  const [openReadyUrl, setOpenReadyUrl] = useState('');

  const kindCounts = useMemo(() => {
    return services.reduce<Record<string, number>>((counts, service) => {
      counts[service.kind] = (counts[service.kind] || 0) + 1;
      return counts;
    }, {});
  }, [services]);
  const loading = inventoryQuery.isLoading && services.length === 0;

  return (
    <ProtectedRoute>
      <PlatformShell
        title="Databases"
        description="Database and cache services discovered inside environments you can access."
      >
        <div className="grid gap-4 md:grid-cols-3">
          <Card>
            <CardBody>
              <p className="text-sm text-content-secondary">Discovered services</p>
              <p className="mt-2 text-3xl font-semibold text-content-primary">{services.length}</p>
            </CardBody>
          </Card>
          <Card>
            <CardBody>
              <p className="text-sm text-content-secondary">Kinds</p>
              <div className="mt-3 flex flex-wrap gap-2">
                {Object.entries(kindCounts).length > 0 ? (
                  Object.entries(kindCounts).map(([kind, count]) => (
                    <Badge key={kind} tone="neutral">
                      {kind}: {count}
                    </Badge>
                  ))
                ) : (
                  <span className="text-sm text-content-muted">No database kinds</span>
                )}
              </div>
            </CardBody>
          </Card>
          <Card>
            <CardBody>
              <p className="text-sm text-content-secondary">Inventory scope</p>
              <p className="mt-2 text-sm font-medium text-content-primary">
                MySQL, MongoDB, Redis, PostgreSQL, Memcached
              </p>
            </CardBody>
          </Card>
        </div>

        <Card>
          <CardHeader>
            <CardTitle>Database Service Inventory</CardTitle>
            <CardDescription>
              Raw database and cache services are inventory only; HTTP launch actions are listed
              under Admin UIs.
            </CardDescription>
          </CardHeader>
          <CardBody>
            {loading ? (
              <div className="space-y-2">
                {[0, 1, 2].map((item) => (
                  <Skeleton key={item} className="h-14 w-full" />
                ))}
              </div>
            ) : services.length === 0 ? (
              <EmptyState
                title="No database services discovered"
                message="No MySQL, MongoDB, Redis, PostgreSQL, or Memcached services were discovered in visible environments."
                guidance="Confirm the namespace is registered as an environment and services use standard Helm labels or EnvPilot labels."
              />
            ) : (
              <Table>
                {launchError ? (
                  <ErrorBanner
                    title="Console launch failed"
                    message={launchError}
                    action={{ label: 'Dismiss', onClick: () => setLaunchError('') }}
                  />
                ) : null}

                {launchStatus ? (
                  <div className="mb-4 flex items-center gap-3 rounded border border-indigo-700/70 bg-indigo-950/30 px-3 py-2 text-sm text-indigo-100">
                    <span className="h-3 w-3 animate-spin rounded-full border-2 border-indigo-200 border-t-transparent" />
                    <span>{launchStatus.message}</span>
                  </div>
                ) : null}

                {openReadyUrl ? (
                  <div className="mb-4 rounded border border-emerald-700/70 bg-emerald-950/30 px-3 py-2 text-sm text-emerald-200">
                    Console is ready.{' '}
                    <a
                      href={openReadyUrl}
                      target="_blank"
                      rel="noreferrer noopener"
                      className="underline"
                      onClick={() => setOpenReadyUrl('')}
                    >
                      Open admin panel →
                    </a>
                  </div>
                ) : null}
                <TableHead>
                  <tr>
                    <TableHeader>Service</TableHeader>
                    <TableHeader>Environment</TableHeader>
                    <TableHeader>Kind</TableHeader>
                    <TableHeader>Admin UI</TableHeader>
                    <TableHeader>Port</TableHeader>
                  </tr>
                </TableHead>
                <TableBody>
                  {services.map((service) => (
                    <TableRow key={`${service.environment}-${service.serviceName}`}>
                      <TableCell className="font-medium text-content-primary">
                        {service.serviceName}
                      </TableCell>
                      <TableCell>
                        <Link
                          className="text-brand-text hover:text-brand-hover"
                          href={`/env/${encodeURIComponent(service.environment)}`}
                        >
                          {service.environment}
                        </Link>
                      </TableCell>
                      <TableCell>
                        <Badge tone="brand">{service.kind}</Badge>
                      </TableCell>
                      <TableCell>
                        {service.adminUiRoute || Boolean(consoleLaunchers[service.kind]) ? (
                          <DatabaseAdminUIAction
                            service={service}
                            isLaunching={launchingTool === `${service.kind}:${service.environment}`}
                            canLaunch={
                              canUseTool(service.kind, 'launch') &&
                              Boolean(consoleLaunchers[service.kind])
                            }
                            launcher={consoleLaunchers[service.kind]}
                            onStart={() => {
                              setLaunchError('');
                              setLaunchStatus(null);
                              setOpenReadyUrl('');
                              setLaunchingTool(`${service.kind}:${service.environment}`);
                            }}
                            onStatus={setLaunchStatus}
                            onSuccess={async (result) => {
                              if (!result.openedInTab && result.url) {
                                setOpenReadyUrl(result.url);
                              }
                            }}
                            onError={(error) => setLaunchError(launchErrorMessage(error))}
                            onComplete={() => {
                              setLaunchingTool('');
                              setLaunchStatus(null);
                            }}
                          />
                        ) : service.proxyAvailable ? (
                          <Badge tone="neutral">Proxy</Badge>
                        ) : (
                          <span className="text-content-muted">—</span>
                        )}
                      </TableCell>
                      <TableCell className="text-content-secondary">
                        {service.port || 'unknown'}
                      </TableCell>
                    </TableRow>
                  ))}
                </TableBody>
              </Table>
            )}
          </CardBody>
        </Card>
      </PlatformShell>
    </ProtectedRoute>
  );
}

type DatabaseAdminUIActionProps = {
  service: {
    environment: string;
    kind: string;
    adminUiRoute?: string;
  };
  isLaunching: boolean;
  canLaunch: boolean;
  launcher?: ConsoleLauncher;
  onStatus: (status: LaunchStatus) => void;
  onStart: () => void;
  onSuccess: (result: { url: string; openedInTab: boolean }) => Promise<void> | void;
  onError: (error: unknown) => void;
  onComplete: () => void;
};

function DatabaseAdminUIAction({
  service,
  isLaunching,
  canLaunch,
  launcher,
  onStatus,
  onStart,
  onSuccess,
  onError,
  onComplete,
}: DatabaseAdminUIActionProps) {
  if (!canLaunch || !launcher) {
    if (service.adminUiRoute) {
      return (
        <Link
          className="text-brand-text hover:text-brand-hover text-sm"
          href={service.adminUiRoute || '#'}
          target="_blank"
          rel="noopener noreferrer"
        >
          Open
        </Link>
      );
    }
    return (
      <button
        type="button"
        className="cursor-not-allowed text-sm font-medium text-content-muted"
        disabled
        title="No console launcher configured for this tool"
      >
        Open
      </button>
    );
  }

  return (
    <button
      type="button"
      className="text-sm font-medium text-brand-text hover:text-brand-hover disabled:cursor-wait disabled:text-content-muted"
      disabled={isLaunching}
      onClick={async () => {
        onStart();
        try {
          const result = await openLaunchedConsole(launcher, service.environment, {
            statusKey: `${service.kind}:${service.environment}`,
            onStatus,
          });
          await onSuccess(result);
        } catch (error) {
          onError(error);
        } finally {
          onComplete();
        }
      }}
    >
      {isLaunching ? 'Opening...' : 'Open'}
    </button>
  );
}
