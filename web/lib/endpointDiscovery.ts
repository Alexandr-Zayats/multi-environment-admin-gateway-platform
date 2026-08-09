import type { ApiService, EnvironmentToolAction, ServiceEndpoint } from '../types/environment';

type LabelMap = Record<string, string>;

export type NormalizedEndpointValue = ServiceEndpoint;

export const TOOL_ENDPOINT_LABEL_KEYS: Record<EnvironmentToolAction, string[]> = {
  mysql: [
    'admin.mysql.url',
    'admin.mysql',
    'mysql.admin.url',
    'mysql-admin-url',
    'mysql_admin_url',
    'mysql.url',
    'mysql_url',
    'mysql-admin',
    'mysql_admin',
    'admin-url',
  ],
  mongodb: [
    'admin.mongodb.url',
    'admin.mongodb',
    'mongodb.admin.url',
    'mongodb-admin-url',
    'mongodb_admin_url',
    'mongodb.url',
    'mongodb_url',
    'mongo-admin',
    'mongo_admin',
    'admin-url',
  ],
  rabbitmq: [
    'admin.rabbitmq.url',
    'admin.rabbitmq',
    'rabbitmq.admin.url',
    'rabbitmq-admin-url',
    'rabbitmq_admin_url',
    'rabbitmq.url',
    'rabbitmq_url',
    'rabbitmq-management',
    'rabbitmq-management-url',
    'admin-url',
  ],
  'admin-ui': ['admin.admin-ui.url', 'admin-ui.admin.url', 'admin-url'],
  redis: ['admin.redis.url', 'redis.admin.url', 'redis-admin-url', 'redis.url', 'redis_url'],
  postgresql: [
    'admin.postgresql.url',
    'admin.postgres.url',
    'postgresql.admin.url',
    'postgresql-admin-url',
    'postgresql.url',
    'postgresql_url',
    'postgres.url',
    'postgres_url',
  ],
  memcached: [
    'admin.memcached.url',
    'memcached.admin.url',
    'memcached-admin-url',
    'memcached.url',
    'memcached_url',
  ],
  logs: [],
};

const ENV_TOOL_HINTS: Record<EnvironmentToolAction, string[]> = {
  mysql: ['mysql', 'mysql-ui', 'mariadb', 'sql'],
  mongodb: ['mongodb', 'mongo', 'mongo-express', 'mongo-express-ui'],
  rabbitmq: ['rabbitmq', 'rabbit', 'mq', 'rabbitmq-management', 'management'],
  'admin-ui': ['admin-ui', 'admin', 'admin-tools', 'application-admin', 'portal'],
  redis: ['redis', 'redis-commander', 'redis-ui'],
  postgresql: ['postgresql', 'postgres', 'pgweb', 'pgadmin'],
  memcached: ['memcached', 'memcache'],
  logs: ['logs'],
};

const TOOL_KIND_SET = new Set<EnvironmentToolAction>([
  'mysql',
  'mongodb',
  'rabbitmq',
  'redis',
  'postgresql',
  'memcached',
  'admin-ui',
  'logs',
]);

function normalizeMap(value?: LabelMap): LabelMap {
  return value || {};
}

export function dedupe<T>(items: T[]): T[] {
  return Array.from(new Set(items));
}

export function toEnvironmentToolKind(value?: string): EnvironmentToolAction | null {
  return value && TOOL_KIND_SET.has(value as EnvironmentToolAction)
    ? (value as EnvironmentToolAction)
    : null;
}

function findExplicitEndpoints(service: ApiService, keys: string[]): ServiceEndpoint[] {
  const labels = normalizeMap(service.labels);
  const out: ServiceEndpoint[] = [];

  for (const key of keys) {
    const rawValue = labels[key];
    if (!rawValue || typeof rawValue !== 'string') {
      continue;
    }

    const normalized = rawValue.trim();
    if (!normalized) {
      continue;
    }

    const isUrl = /^https?:\/\//.test(normalized);
    const value = isUrl ? normalized : normalized.replace(/^([^:]+):\/\//, '');

    out.push({
      label: key,
      value: isUrl ? normalized : `http://${value}`,
    });
  }

  return out;
}

function findHttpEndpoints(service: ApiService): ServiceEndpoint[] {
  const labels = normalizeMap(service.labels);
  const candidates: ServiceEndpoint[] = [];

  const directCandidates = Object.entries(labels)
    .filter(([, value]) => typeof value === 'string' && /^https?:\/\//.test(value))
    .map(([key, value]) => ({ label: key, value }));

  candidates.push(...directCandidates);

  if (!service.clusterIP || service.clusterIP === 'None') {
    return candidates;
  }

  const tcpPorts = service.ports.filter((port) => String(port.protocol).toUpperCase() === 'TCP');
  const allHints = [...ENV_TOOL_HINTS.mysql, ...ENV_TOOL_HINTS.mongodb, ...ENV_TOOL_HINTS.rabbitmq];

  const namedPorts = tcpPorts
    .filter((port) => {
      const normalized = (port.name || '').toLowerCase();
      return allHints.some((needle) => normalized.includes(needle));
    })
    .map((port) => ({
      label: `service.${service.name}.port.${port.name || String(port.port)}`,
      value: `http://${service.clusterIP}:${port.port}`,
    }));

  const typicalPorts = [80, 443, 8080, 8081, 3000, 3001, 15672, 9000]
    .map((candidatePort) => tcpPorts.find((port) => port.port === candidatePort))
    .filter((value): value is ApiService['ports'][number] => Boolean(value))
    .map((port) => ({
      label: `service.${service.name}.port.${port.port}`,
      value: `${port.port === 443 ? 'https' : 'http'}://${service.clusterIP}:${port.port}`,
    }));

  candidates.push(...namedPorts);

  if (namedPorts.length === 0) {
    candidates.push(...typicalPorts);
  }

  return candidates;
}

export function getServiceEndpointCandidates(
  service: ApiService,
  kind?: EnvironmentToolAction | null,
): ServiceEndpoint[] {
  const explicit = kind ? findExplicitEndpoints(service, TOOL_ENDPOINT_LABEL_KEYS[kind]) : [];
  const http = findHttpEndpoints(service);
  const fallback =
    !service.clusterIP || service.clusterIP === 'None'
      ? []
      : [
          {
            label: 'cluster-ip',
            value: `http://${service.clusterIP}`,
          },
        ];

  return dedupe([...explicit, ...http, ...fallback]);
}

export function getServicePortEndpoints(service: ApiService): ServiceEndpoint[] {
  const cluster =
    service.clusterIP && service.clusterIP !== 'None' ? service.clusterIP : 'cluster-ip-not-set';
  if (service.ports.length === 0) {
    return [{ label: 'ports', value: `${cluster}` }];
  }

  return service.ports.map((port) => ({
    label: `${port.name || 'port'}/${port.protocol}`,
    value: `${cluster}:${port.port} -> ${port.targetPort}`,
  }));
}
