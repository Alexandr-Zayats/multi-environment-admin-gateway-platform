import { PlatformShell } from '../components/PlatformShell';
import { ProtectedRoute } from '../components/ProtectedRoute';
import {
  Badge,
  Button,
  Card,
  CardBody,
  CardDescription,
  CardHeader,
  CardTitle,
  EmptyState,
  Skeleton,
} from '../components/ui';
import { useDiscoveryDiagnostics, useOperationalStatus } from '../lib/environmentHooks';

function statusTone(available?: boolean) {
  return available ? 'success' : 'warning';
}

export default function MetricsPage() {
  const operationalStatusQuery = useOperationalStatus();
  const diagnosticsQuery = useDiscoveryDiagnostics();
  const status = operationalStatusQuery.data;
  const diagnostics = diagnosticsQuery.data;
  const loading = operationalStatusQuery.isLoading || diagnosticsQuery.isLoading;

  return (
    <ProtectedRoute>
      <PlatformShell
        title="Metrics"
        description="Gateway health, discovery metrics, and Prometheus scrape readiness."
      >
        {loading && !status && !diagnostics ? (
          <div className="grid gap-4 md:grid-cols-3">
            {[0, 1, 2, 3, 4, 5].map((item) => (
              <Skeleton key={item} className="h-28 w-full" />
            ))}
          </div>
        ) : operationalStatusQuery.error || diagnosticsQuery.error ? (
          <EmptyState
            title="Metrics status unavailable"
            message="The gateway could not load operational status or discovery diagnostics."
            guidance="Retry the status calls before troubleshooting Prometheus scrape configuration."
            actions={[
              { label: 'Retry status', onClick: () => void operationalStatusQuery.refetch() },
              { label: 'Retry diagnostics', onClick: () => void diagnosticsQuery.refetch() },
            ]}
          />
        ) : (
          <>
            <div className="grid gap-4 md:grid-cols-3">
              <Card>
                <CardBody>
                  <div className="flex items-center justify-between gap-3">
                    <p className="text-sm text-slate-400">Kubernetes</p>
                    <Badge tone={statusTone(status?.kubernetes.available)}>
                      {status?.kubernetes.status || 'unknown'}
                    </Badge>
                  </div>
                  <p className="mt-2 text-sm text-slate-300">
                    {status?.kubernetes.serverVersion ||
                      diagnostics?.kubernetes.serverVersion ||
                      'No server version'}
                  </p>
                </CardBody>
              </Card>
              <Card>
                <CardBody>
                  <p className="text-sm text-slate-400">Discovered environments</p>
                  <p className="mt-2 text-3xl font-semibold text-slate-100">
                    {status?.environments.count ?? diagnostics?.namespaces.count ?? 0}
                  </p>
                </CardBody>
              </Card>
              <Card>
                <CardBody>
                  <p className="text-sm text-slate-400">Active proxy routes</p>
                  <p className="mt-2 text-3xl font-semibold text-slate-100">
                    {status?.proxyRoutes.active ?? diagnostics?.proxyRoutes.active ?? 0}
                  </p>
                </CardBody>
              </Card>
              <Card>
                <CardBody>
                  <p className="text-sm text-slate-400">Sessions</p>
                  <p className="mt-2 text-3xl font-semibold text-slate-100">
                    {status?.sessions.active ?? 0}
                  </p>
                  <p className="mt-1 text-xs text-slate-500">
                    mysql {status?.sessions.mysql ?? 0}, mongo {status?.sessions.mongo ?? 0}
                  </p>
                </CardBody>
              </Card>
              <Card>
                <CardBody>
                  <p className="text-sm text-slate-400">Websocket connections</p>
                  <p className="mt-2 text-3xl font-semibold text-slate-100">
                    {status?.websockets.active ?? 0}
                  </p>
                </CardBody>
              </Card>
              <Card>
                <CardBody>
                  <p className="text-sm text-slate-400">Service inventory</p>
                  <p className="mt-2 text-3xl font-semibold text-slate-100">
                    {diagnostics?.services.count ?? 0}
                  </p>
                </CardBody>
              </Card>
            </div>

            <Card>
              <CardHeader>
                <CardTitle>Discovery Metrics Summary</CardTitle>
                <CardDescription>
                  Current informer-derived counts grouped by service kind.
                </CardDescription>
              </CardHeader>
              <CardBody>
                <div className="flex flex-wrap gap-2">
                  {Object.entries(diagnostics?.services.byKind || {}).filter(
                    ([, count]) => count > 0,
                  ).length > 0 ? (
                    Object.entries(diagnostics?.services.byKind || {})
                      .filter(([, count]) => count > 0)
                      .map(([kind, count]) => (
                        <Badge key={kind} tone="neutral">
                          {kind}: {count}
                        </Badge>
                      ))
                  ) : (
                    <p className="text-sm text-slate-400">No service kind metrics are available.</p>
                  )}
                </div>
                <div className="mt-5 flex flex-wrap gap-2">
                  <Button
                    type="button"
                    variant="secondary"
                    onClick={() => void operationalStatusQuery.refetch()}
                  >
                    Refresh status
                  </Button>
                  <Button
                    type="button"
                    variant="secondary"
                    onClick={() => void diagnosticsQuery.refetch()}
                  >
                    Refresh diagnostics
                  </Button>
                  <Badge tone="muted" className="rounded-md px-3 py-2">
                    Backend exposes Prometheus at /metrics
                  </Badge>
                </div>
              </CardBody>
            </Card>
          </>
        )}
      </PlatformShell>
    </ProtectedRoute>
  );
}
