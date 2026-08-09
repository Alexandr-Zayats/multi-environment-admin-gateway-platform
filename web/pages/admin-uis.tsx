import Link from 'next/link';
import { useMemo, useState } from 'react';
import { PlatformShell } from '../components/PlatformShell';
import { ProtectedRoute } from '../components/ProtectedRoute';
import { ErrorBanner } from '../components/ErrorBanner';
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
import { useAdminUIInventory } from '../lib/environmentHooks';
import {
  isApiError,
  launchMySQLConsole,
  launchMongoDBConsole,
  launchPostgreSQLConsole,
  launchRabbitMQConsole,
  launchRedisConsole,
} from '../lib/api';
import { openLaunchedConsole, type ConsoleLauncher, type LaunchStatus } from '../lib/consoleUtils';

const consoleLaunchers: Record<string, ConsoleLauncher> = {
  mysql: launchMySQLConsole,
  mongodb: launchMongoDBConsole,
  rabbitmq: launchRabbitMQConsole,
  redis: launchRedisConsole,
  postgresql: launchPostgreSQLConsole,
};

function adminUIDisplayName(tool: string, serviceName: string): string {
  if (tool === 'mysql') {
    return 'phpMyAdmin';
  }
  if (tool === 'mongodb') {
    return 'Mongo Express';
  }
  if (tool === 'rabbitmq') {
    return 'RabbitMQ Management';
  }
  return serviceName;
}

function apiErrorText(value: unknown, key: 'error' | 'hint'): string {
  if (!value || typeof value !== 'object' || !(key in value)) {
    return '';
  }
  const nested = (value as Record<string, unknown>)[key];
  return typeof nested === 'string' ? nested : '';
}

function launchErrorMessage(error: unknown): string {
  if (isApiError(error)) {
    const message = apiErrorText(error.body, 'error');
    const hint = apiErrorText(error.body, 'hint');
    if (message && hint) {
      return `${message}. Hint: ${hint}`;
    }
    if (message) {
      return message;
    }
    if (typeof error.body === 'string' && error.body.trim() !== '') {
      return error.body;
    }
  }
  return error instanceof Error ? error.message : 'Failed to open console';
}

export default function AdminUIsPage() {
  const inventoryQuery = useAdminUIInventory();
  const adminRoutes = useMemo(() => inventoryQuery.data || [], [inventoryQuery.data]);
  const [launchingTool, setLaunchingTool] = useState('');
  const [launchError, setLaunchError] = useState('');
  const [launchStatus, setLaunchStatus] = useState<LaunchStatus>(null);
  const [openReadyUrl, setOpenReadyUrl] = useState('');
  const loading = useMemo(
    () => inventoryQuery.isLoading && adminRoutes.length === 0,
    [inventoryQuery.isLoading, adminRoutes.length],
  );
  const visibleEnvironmentCount = useMemo(
    () => new Set(adminRoutes.map((route) => route.environment)).size,
    [adminRoutes],
  );

  const openConsoleWithFallback = async (
    launcher: ConsoleLauncher,
    environment: string,
    options: {
      timeoutMs?: number;
      timeoutMessage?: string;
      statusKey?: string;
      onStatus?: (status: LaunchStatus) => void;
    },
  ) => {
    const result = await openLaunchedConsole(launcher, environment, options);
    if (!result.openedInTab) {
      setOpenReadyUrl(result.url);
    }
  };

  return (
    <ProtectedRoute>
      <PlatformShell
        title="Admin UIs"
        description="On-demand administrative interfaces discovered across visible environments."
      >
        <div className="grid gap-4 md:grid-cols-3">
          <Card>
            <CardBody>
              <p className="text-sm text-content-secondary">Available admin routes</p>
              <p className="mt-2 text-3xl font-semibold text-content-primary">
                {adminRoutes.length}
              </p>
            </CardBody>
          </Card>
          <Card>
            <CardBody>
              <p className="text-sm text-content-secondary">Visible environments</p>
              <p className="mt-2 text-3xl font-semibold text-content-primary">
                {visibleEnvironmentCount}
              </p>
            </CardBody>
          </Card>
          <Card>
            <CardBody>
              <p className="text-sm text-content-secondary">Supported tools</p>
              <p className="mt-2 text-sm font-medium text-content-primary">
                phpMyAdmin, Mongo Express, RabbitMQ Management, Redis Commander, pgweb
              </p>
            </CardBody>
          </Card>
        </div>

        <Card>
          <CardHeader>
            <CardTitle>Admin UI Inventory</CardTitle>
            <CardDescription>
              Tools launch through the gateway console manager and spawn an admin pod on demand.
            </CardDescription>
          </CardHeader>
          <CardBody>
            {loading ? (
              <div className="space-y-2">
                {[0, 1, 2].map((item) => (
                  <Skeleton key={item} className="h-14 w-full" />
                ))}
              </div>
            ) : adminRoutes.length === 0 ? (
              <EmptyState
                title="No admin UI routes discovered"
                message="No supported admin UI tools are available for your visible environments."
                guidance="Check service discovery diagnostics and confirm the backing database or queue services are discovered."
              />
            ) : (
              <div className="space-y-4">
                {launchError ? (
                  <ErrorBanner
                    title="Console launch failed"
                    message={launchError}
                    action={{ label: 'Dismiss', onClick: () => setLaunchError('') }}
                  />
                ) : null}

                {launchStatus ? (
                  <div className="flex items-center gap-3 rounded border border-indigo-700/70 bg-indigo-950/30 px-3 py-2 text-sm text-indigo-100">
                    <span className="h-3 w-3 animate-spin rounded-full border-2 border-indigo-200 border-t-transparent" />
                    <span>{launchStatus.message}</span>
                  </div>
                ) : null}

                {openReadyUrl ? (
                  <div className="rounded border border-emerald-700/70 bg-emerald-950/30 px-3 py-2 text-sm text-emerald-200">
                    Console is ready.{' '}
                    <a
                      href={openReadyUrl}
                      target="_blank"
                      rel="noreferrer noopener"
                      className="underline"
                      onClick={() => setOpenReadyUrl('')}
                    >
                      Open admin panel
                    </a>
                  </div>
                ) : null}

                <Table>
                  <TableHead>
                    <tr>
                      <TableHeader>Admin UI</TableHeader>
                      <TableHeader>Environment</TableHeader>
                      <TableHeader>Service</TableHeader>
                      <TableHeader>Tool</TableHeader>
                      <TableHeader>Ports</TableHeader>
                      <TableHeader>Action</TableHeader>
                    </tr>
                  </TableHead>
                  <TableBody>
                    {adminRoutes.map((route) => {
                      const launchKey = `${route.tool}:${route.environment}`;
                      const launcher = consoleLaunchers[route.tool];
                      const isLaunching = launchingTool === launchKey;

                      return (
                        <TableRow key={`${route.environment}-${route.tool}-${route.serviceName}`}>
                          <TableCell className="font-medium text-content-primary">
                            {adminUIDisplayName(route.tool, route.serviceName)}
                          </TableCell>
                          <TableCell>
                            <Link
                              className="text-brand-text hover:text-brand-hover"
                              href={`/env/${encodeURIComponent(route.environment)}`}
                            >
                              {route.environment}
                            </Link>
                          </TableCell>
                          <TableCell className="text-content-primary">
                            {route.serviceName}
                          </TableCell>
                          <TableCell>
                            <Badge tone="brand">{route.tool}</Badge>
                          </TableCell>
                          <TableCell className="text-content-secondary">
                            {route.scheme}:{route.port}
                          </TableCell>
                          <TableCell>
                            {route.launchAllowed === false || !launcher ? (
                              <button
                                type="button"
                                className="cursor-not-allowed text-sm font-medium text-content-muted"
                                disabled
                                title={
                                  route.forbiddenReason ||
                                  (!launcher
                                    ? 'Console launcher is not configured for this tool'
                                    : 'Access restricted: contact platform team')
                                }
                              >
                                Open
                              </button>
                            ) : (
                              <button
                                type="button"
                                className="text-sm font-medium text-brand-text hover:text-brand-hover disabled:cursor-wait disabled:text-content-muted"
                                disabled={isLaunching}
                                onClick={async () => {
                                  setLaunchError('');
                                  setLaunchStatus(null);
                                  setOpenReadyUrl('');
                                  setLaunchingTool(launchKey);
                                  try {
                                    await openConsoleWithFallback(launcher, route.environment, {
                                      statusKey: launchKey,
                                      onStatus: setLaunchStatus,
                                    });
                                  } catch (error) {
                                    setLaunchError(launchErrorMessage(error));
                                  } finally {
                                    setLaunchingTool('');
                                    setLaunchStatus(null);
                                  }
                                }}
                              >
                                {isLaunching ? 'Opening...' : 'Open'}
                              </button>
                            )}
                          </TableCell>
                        </TableRow>
                      );
                    })}
                  </TableBody>
                </Table>
              </div>
            )}
          </CardBody>
        </Card>
      </PlatformShell>
    </ProtectedRoute>
  );
}
