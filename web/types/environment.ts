export type LabelMap = Record<string, string>;

export type ApiEnvironment = {
  name: string;
  labels: LabelMap;
  annotations: LabelMap;
  createdAt: string;
};

export type ApiEnvironmentGroup = {
  name: string;
  namespaces: string[];
  environments: ApiEnvironment[];
};

export type EnvironmentHealthStatus = 'healthy' | 'degraded' | 'failed' | 'terminating';

export type EnvironmentHealthComponent = {
  total: number;
  ready: number;
  warnings?: string[];
};

export type EnvironmentHealth = {
  environment: string;
  status: EnvironmentHealthStatus;
  message: string;
  components: Record<string, EnvironmentHealthComponent>;
  updatedAt: string;
};

export type ServiceKind = 'mysql' | 'mongodb' | 'rabbitmq' | 'redis' | (string & {});

export type ServicePort = {
  name: string;
  protocol: string;
  port: number;
  targetPort: string;
  nodePort?: number;
};

export type ApiService = {
  name: string;
  kind: ServiceKind;
  environment: string;
  namespace: string;
  clusterIP: string;
  labels: LabelMap;
  ports: ServicePort[];
};

export type EnrichedEnvironment = ApiEnvironment & {
  namespace: string;
  namespaceForDisplay: string;
  tools: ServiceKind[];
  proxyTools: string[];
  proxyRouteCount: number;
  status: EnvironmentHealthStatus;
  health: EnvironmentHealth | undefined;
};

export type ProxyRoutes = Record<string, Record<string, ApiService[]>>;

export type AdminUIInventoryItem = {
  environment: string;
  namespace: string;
  tool: string;
  kind: 'admin-ui';
  serviceName: string;
  port: number;
  scheme: string;
  route: string;
  status: string;
  launchAllowed?: boolean;
  forbiddenReason?: string;
};

export type DatabaseInventoryItem = {
  environment: string;
  namespace: string;
  kind: ServiceKind;
  serviceName: string;
  port: number;
  proxyAvailable: boolean;
  adminUiServiceName?: string;
  adminUiRoute?: string;
};

export type QueueInventoryItem = {
  environment: string;
  namespace: string;
  kind: ServiceKind;
  serviceName: string;
  port: number;
  managementAvailable: boolean;
  managementRoute?: string;
};

export type ServiceInventoryItem = {
  environment: string;
  namespace: string;
  kind: ServiceKind;
  serviceName: string;
  clusterIP: string;
  ports: ServicePort[];
};

export type AdminUI = {
  name: string;
  environment: string;
  namespace: string;
  serviceName: string;
  clusterIP: string;
  port: number;
  path: string;
  labels?: LabelMap;
  annotations?: LabelMap;
};

export type LabelFilter = {
  key: string;
  value?: string;
};

export type EnvironmentToolAction =
  | 'mysql'
  | 'rabbitmq'
  | 'mongodb'
  | 'redis'
  | 'postgresql'
  | 'memcached'
  | 'admin-ui'
  | 'logs';

export type ServiceEndpoint = {
  label: string;
  value: string;
};

export type ConsoleLaunchResponse = {
  url: string;
  proxy_path?: string;
  status?: string;
  environment: string;
  server: string;
  expiresAt: string;
};

export type MySQLConsoleLaunchResponse = ConsoleLaunchResponse;
export type MongoDBConsoleLaunchResponse = ConsoleLaunchResponse;
export type RabbitMQConsoleLaunchResponse = ConsoleLaunchResponse;
export type RedisConsoleLaunchResponse = ConsoleLaunchResponse;
export type PostgreSQLConsoleLaunchResponse = ConsoleLaunchResponse;

export type PodContainer = {
  name: string;
  ready: boolean;
  restarts: number;
};

export type PodSummary = {
  name: string;
  namespace: string;
  phase: string;
  labels: LabelMap;
  containers: PodContainer[];
};

export type LogStreamMessage = {
  type: 'line' | 'error' | 'complete';
  pod?: string;
  container?: string;
  line?: string;
  message?: string;
};

export type InformerDiagnostics = {
  synced: boolean;
  status?: 'ok' | 'unknown' | 'stale' | 'expired' | 'unsynced' | string;
  lastSyncAt?: string;
  syncDuration?: string;
  lastEventAt?: string;
  lastEventAgeSeconds?: number;
  staleThresholdSeconds?: number;
  watchdogEnabled?: boolean;
  watchdogStaleAfter?: string;
  watchdogRestartCount?: number;
  watchdogLastRestartAt?: string;
  watchdogLastRestartReason?: string;
};

export type DiscoveryDiagnostics = {
  kubernetes: {
    enabled: boolean;
    available: boolean;
    status: string;
    serverVersion?: string;
    checkDuration?: string;
    checkedAt?: string;
    error?: string;
  };
  namespaces: {
    count: number;
  };
  services: {
    count: number;
    byKind: Record<string, number>;
    watchedNamespaces?: number;
    environmentNamespaces?: number;
    rawWatchedServices?: number;
    rawServiceEvents?: number;
    servicesInEnvironmentNamespaces?: number;
    ignoredHeadlessServices?: number;
    ignoredNonEnvironmentServices?: number;
    classifiedServices?: number;
    classifiedServiceKinds?: Record<string, number>;
    adminUiCandidates?: number;
    totalClassifierWarnings?: number;
    lastClassifierWarnings?: string[];
  };
  adminUI: {
    count: number;
  };
  proxyRoutes: {
    active: number;
    generatedProxyRoutes?: number;
    lastProxyRouteCacheRefreshAt?: string;
    lastProxyRouteUpdateAt?: string;
    lastSuccessfulRouteGenerationAt?: string;
  };
  informers: {
    namespaces?: InformerDiagnostics;
    services?: InformerDiagnostics;
    adminUI?: InformerDiagnostics;
  };
  informerLag?: {
    ageSeconds: number;
    status: 'ok' | 'unknown' | 'stale' | 'expired' | 'unsynced' | string;
    thresholdSeconds: number;
  };
  generatedAt?: string;
  updatedAt: string;
  watchedNamespaces?: number;
  environmentNamespaces?: number;
  rawWatchedServices?: number;
  rawServiceEvents?: number;
  servicesInEnvironmentNamespaces?: number;
  ignoredHeadlessServices?: number;
  ignoredNonEnvironmentServices?: number;
  classifiedServiceKinds?: Record<string, number>;
  adminUiCandidates?: number;
  generatedProxyRoutes?: number;
  lastNamespaceInformerSync?: string;
  lastNamespaceEventAt?: string;
  lastServiceInformerSync?: string;
  lastServiceEventAt?: string;
  lastProxyRouteCacheRefreshAt?: string;
  lastProxyRouteUpdateAt?: string;
  lastSuccessfulRouteGenerationAt?: string;
  classifierWarnings?: string[];
};

export type OperationalStatus = {
  kubernetes: {
    enabled: boolean;
    available: boolean;
    status: string;
    serverVersion?: string;
    checkedAt?: string;
    error?: string;
  };
  environments: {
    count: number;
  };
  proxyRoutes: {
    active: number;
  };
  sessions: {
    active: number;
    mysql: number;
    mongo: number;
  };
  websockets: {
    active: number;
  };
  auth: {
    enabled: boolean;
    provider: string;
    status: string;
  };
  mongo?: {
    activeInstances: number;
  };
  updatedAt: string;
};
