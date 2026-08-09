import Link from 'next/link';
import { useState } from 'react';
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
import { useQueueInventory } from '../lib/environmentHooks';
import { useAuth } from '../lib/auth';
import { launchRabbitMQConsole } from '../lib/api';

export default function QueuesPage() {
  const inventoryQuery = useQueueInventory();
  const services = inventoryQuery.data || [];
  const loading = inventoryQuery.isLoading && services.length === 0;
  const { canUseTool } = useAuth();
  const [launchingRoute, setLaunchingRoute] = useState('');

  return (
    <ProtectedRoute>
      <PlatformShell
        title="Queues"
        description="Queue services discovered inside environments you can access."
      >
        <div className="grid gap-4 md:grid-cols-2">
          <Card>
            <CardBody>
              <p className="text-sm text-slate-400">Discovered queue services</p>
              <p className="mt-2 text-3xl font-semibold text-slate-100">{services.length}</p>
            </CardBody>
          </Card>
          <Card>
            <CardBody>
              <p className="text-sm text-slate-400">Supported queues</p>
              <p className="mt-2 text-sm font-medium text-slate-100">
                RabbitMQ with optional management UI route
              </p>
            </CardBody>
          </Card>
        </div>

        <Card>
          <CardHeader>
            <CardTitle>Queue Service Inventory</CardTitle>
            <CardDescription>
              RabbitMQ service inventory is separate from the HTTP management route in Admin UIs.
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
                title="No queue services discovered"
                message="No RabbitMQ services were discovered in visible environments."
                guidance="Confirm service discovery is healthy and RabbitMQ services use standard Helm labels or EnvPilot labels."
              />
            ) : (
              <Table>
                <TableHead>
                  <tr>
                    <TableHeader>Service</TableHeader>
                    <TableHeader>Environment</TableHeader>
                    <TableHeader>Kind</TableHeader>
                    <TableHeader>Management UI</TableHeader>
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
                        {service.managementRoute && canUseTool('rabbitmq', 'read') ? (
                          <button
                            type="button"
                            className="text-brand-text hover:text-brand-hover text-sm"
                            disabled={launchingRoute === service.managementRoute}
                            onClick={async () => {
                              setLaunchingRoute(service.managementRoute || '');
                              try {
                                const result = await launchRabbitMQConsole(service.environment);
                                window.open(result.url, '_blank', 'noopener,noreferrer');
                              } finally {
                                setLaunchingRoute('');
                              }
                            }}
                          >
                            {launchingRoute === service.managementRoute ? 'Opening' : 'Open'}
                          </button>
                        ) : service.managementAvailable ? (
                          <span className="text-content-secondary text-sm">available</span>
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
