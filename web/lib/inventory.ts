import type { ApiEnvironment, ApiService, ProxyRoutes } from '../types/environment';

export const databaseServiceKinds = ['mysql', 'mongodb', 'redis', 'postgresql', 'memcached'];
export const queueServiceKinds = ['rabbitmq'];
export const adminRouteKinds = ['mysql', 'mongodb', 'rabbitmq'];

export type ServiceQueryResult = {
  data?: ApiService[];
  status?: string;
};

export type ServiceInventoryItem = ApiService & {
  environmentLabels: Record<string, string>;
};

export type AdminRouteInventoryItem = ApiService & {
  tool: string;
  displayName: string;
};

export function serviceKindCount(
  byKind: Record<string, number> | undefined,
  kinds: string[],
): number {
  return kinds.reduce((total, kind) => total + (byKind?.[kind] || 0), 0);
}

export function servicesForVisibleEnvironments(
  environments: ApiEnvironment[],
  serviceQueries: ServiceQueryResult[],
  canReadEnvironment: (labels: Record<string, string>) => boolean,
): ServiceInventoryItem[] {
  return environments.flatMap((environment, index) => {
    if (!canReadEnvironment(environment.labels || {})) {
      return [];
    }

    const query = serviceQueries[index];
    if (!query || query.status === 'pending' || query.status === 'error') {
      return [];
    }

    return (query.data || []).map((service) => ({
      ...service,
      environmentLabels: environment.labels || {},
    }));
  });
}

export function filterServicesByKind(
  services: ServiceInventoryItem[],
  kinds: string[],
): ServiceInventoryItem[] {
  const kindSet = new Set(kinds);
  return services
    .filter((service) => kindSet.has(service.kind))
    .sort(
      (left, right) =>
        left.environment.localeCompare(right.environment) || left.name.localeCompare(right.name),
    );
}

export function flattenAdminRoutes(
  routes: ProxyRoutes | undefined,
  visibleEnvironmentNames: Set<string>,
  canUseTool: (tool: string, action: 'read' | 'launch') => boolean,
): AdminRouteInventoryItem[] {
  if (!routes) {
    return [];
  }

  return Object.entries(routes)
    .flatMap(([environment, byTool]) => {
      if (!visibleEnvironmentNames.has(environment)) {
        return [];
      }

      return Object.entries(byTool).flatMap(([tool, services]) => {
        if (!adminRouteKinds.includes(tool) || !canUseTool(tool, 'read')) {
          return [];
        }

        return (services || []).map((service) => ({
          ...service,
          tool,
          displayName: adminRouteDisplayName(tool, service.name),
        }));
      });
    })
    .sort(
      (left, right) =>
        left.environment.localeCompare(right.environment) || left.tool.localeCompare(right.tool),
    );
}

export function adminRouteDisplayName(tool: string, serviceName: string): string {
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

export function primaryPortLabel(service: Pick<ApiService, 'ports'>): string {
  if (!service.ports.length) {
    return 'no ports';
  }

  return service.ports
    .map((port) => `${port.name || port.port}:${port.port}/${port.protocol}`)
    .join(', ');
}
