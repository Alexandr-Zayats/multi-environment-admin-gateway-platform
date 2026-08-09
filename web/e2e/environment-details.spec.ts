import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';
const now = '2026-05-28T12:00:00.000Z';

type ToolPermission = {
  read: boolean;
  launch: boolean;
};

type MockOptions = {
  permissions?: Record<string, ToolPermission>;
  proxyRoutes?: Record<string, Record<string, unknown[]>>;
  services?: unknown[];
  environments?: unknown[];
  podsStatus?: number;
};

const environment = {
  name: 'dev-cms',
  labels: {
    'envpilot.io/environment': 'true',
    'app.kubernetes.io/managed-by': 'helm',
    'helm.toolkit.fluxcd.io/namespace': 'dev-cms',
    'very.long.kubernetes.io/label-key-that-should-wrap-without-overlapping-values':
      'very-long-label-value-that-should-wrap-safely-without-horizontal-overflow',
    owner: 'platform',
  },
  annotations: {
    'meta.helm.sh/release-name': 'backend',
    'very.long.kubernetes.io/annotation-key-that-should-wrap-without-overlapping-values':
      'very-long-annotation-value-that-should-wrap-safely-without-horizontal-overflow',
  },
  createdAt: now,
};

function port(name: string, value: number) {
  return {
    name,
    protocol: 'TCP',
    port: value,
    targetPort: name,
  };
}

function service(
  name: string,
  kind: string,
  ports: ReturnType<typeof port>[],
  labels: Record<string, string> = {},
) {
  return {
    name,
    kind,
    environment: 'dev-cms',
    namespace: 'dev-cms',
    clusterIP: '10.52.0.10',
    labels,
    ports,
  };
}

const mysql = service('mysql', 'mysql', [port('mysql', 3306)], {
  'app.kubernetes.io/name': 'mysql',
  'app.kubernetes.io/component': 'primary',
  'app.kubernetes.io/part-of': 'mysql',
});
const mongodb = service('backend-mongodb', 'mongodb', [port('mongodb', 27017)], {
  'app.kubernetes.io/name': 'mongodb',
  'app.kubernetes.io/component': 'mongodb',
});
const mongoExpress = service('mongo-express', 'mongodb', [port('http', 8081)], {
  app: 'mongo-express',
});
const phpmyadmin = service('phpmyadmin', 'mysql', [port('http', 80), port('https', 443)], {
  'app.kubernetes.io/name': 'phpmyadmin',
});
const rabbitmq = service('rabbitmq', 'rabbitmq', [port('amqp', 5672), port('http-stats', 15672)], {
  'app.kubernetes.io/name': 'rabbitmq',
});
const redis = service('redis-master', 'redis', [port('tcp-redis', 6379)], {
  'app.kubernetes.io/name': 'redis',
  'app.kubernetes.io/component': 'master',
});
const postgresql = service('postgresql', 'postgresql', [port('tcp-postgresql', 5432)], {
  'app.kubernetes.io/name': 'postgresql',
});
const memcached = service('memcached', 'memcached', [port('memcache', 11211)], {
  'app.kubernetes.io/name': 'memcached',
});

const devServices = [
  mysql,
  mongodb,
  mongoExpress,
  phpmyadmin,
  rabbitmq,
  redis,
  postgresql,
  memcached,
];

const devProxyRoutes = {
  'dev-cms': {
    mysql: [phpmyadmin],
    mongodb: [mongoExpress],
    rabbitmq: [rabbitmq],
  },
};

function permissionsFor(tools: string[]) {
  return Object.fromEntries(
    ['mysql', 'mongodb', 'rabbitmq', 'redis', 'admin-ui', 'logs'].map((tool) => [
      tool,
      {
        read: tools.includes(tool),
        launch: tools.includes(tool) && tool !== 'logs',
      },
    ]),
  );
}

async function mockGateway(page: Page, options: MockOptions = {}) {
  const permissions =
    options.permissions || permissionsFor(['mysql', 'mongodb', 'rabbitmq', 'admin-ui', 'logs']);
  const services = options.services || devServices;
  const proxyRoutes = options.proxyRoutes || devProxyRoutes;
  const environments = options.environments || [environment];

  await page.route('**/api/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ email: 'operator@example.org', name: 'Operator', avatar: '' }),
    });
  });
  await page.route('**/api/me/permissions', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        email: 'operator@example.org',
        role: 'admin',
        roles: ['admin'],
        teams: ['platform'],
        ownershipLabelKey: 'owner',
        canViewAllEnvironments: true,
        permissions,
      }),
    });
  });
  await page.route('**/api/environments/dev-cms/services', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(services),
    });
  });
  await page.route('**/api/environments/dev-cms/health', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        environment: 'dev-cms',
        status: 'healthy',
        message: 'dev-cms is healthy',
        components: {
          deployments: { total: 12, ready: 12 },
          pods: { total: 18, ready: 18 },
          services: { total: 18, ready: 18 },
        },
        updatedAt: now,
      }),
    });
  });
  await page.route('**/api/environments/dev-cms/admin-ui', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/environments/dev-cms/logs/pods', async (route) => {
    if (options.podsStatus) {
      await route.fulfill({
        status: options.podsStatus,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'forbidden' }),
      });
      return;
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/environments/health', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify([
        {
          environment: 'dev-cms',
          status: 'healthy',
          message: 'ready',
          components: {},
          updatedAt: now,
        },
      ]),
    });
  });
  await page.route('**/api/environments', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(environments),
    });
  });
  await page.route('**/api/proxy/routes', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(proxyRoutes),
    });
  });
  await page.route('**/api/admin-uis', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/databases', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/queues', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/services', async (route) => {
    await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/discovery/diagnostics', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok', checkedAt: now },
        namespaces: { count: 1 },
        services: {
          count: services.length,
          byKind: { mysql: 2, mongodb: 2, rabbitmq: 1, redis: 1 },
          rawWatchedServices: services.length,
          servicesInEnvironmentNamespaces: services.length,
          ignoredHeadlessServices: 0,
          ignoredNonEnvironmentServices: 0,
          classifiedServices: services.length,
          adminUiCandidates: 3,
        },
        adminUI: { count: 3 },
        proxyRoutes: {
          active: Object.values(proxyRoutes['dev-cms'] || {}).flat().length,
          generatedProxyRoutes: 3,
        },
        informers: {},
        updatedAt: now,
      }),
    });
  });
  await page.route('**/api/operational/status', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok', checkedAt: now },
        environments: { count: 1 },
        proxyRoutes: { active: Object.values(proxyRoutes['dev-cms'] || {}).flat().length },
        sessions: { active: 1, mysql: 0, mongo: 0 },
        websockets: { active: 0 },
        auth: { enabled: true, provider: 'google', status: 'ok' },
        updatedAt: now,
      }),
    });
  });
  await page.route('**/api/events', async (route) => {
    await route.fulfill({ status: 204, body: '' });
  });
}

test('environment details renders services, admin UIs, proxy routes, and route-backed tools consistently', async ({
  page,
}) => {
  await mockGateway(page);

  await page.goto(`${appURL}/env/dev-cms`);

  await expect(page.getByRole('heading', { name: 'Available tools' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open MySQL', exact: true })).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Open MongoDB', exact: true })).toBeEnabled();
  await expect(page.getByRole('button', { name: 'Open RabbitMQ', exact: true })).toBeEnabled();

  const proxyRoutesSection = page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Proxy routes' }) });
  await expect(proxyRoutesSection).toContainText('mysql');
  await expect(proxyRoutesSection).toContainText('phpmyadmin:80');
  await expect(proxyRoutesSection).toContainText('/proxy/mysql/dev-cms');
  await expect(proxyRoutesSection).toContainText('mongodb');
  await expect(proxyRoutesSection).toContainText('mongo-express:8081');
  await expect(proxyRoutesSection).toContainText('/proxy/mongodb/dev-cms');
  await expect(proxyRoutesSection).toContainText('rabbitmq');
  await expect(proxyRoutesSection).toContainText('rabbitmq:15672');
  await expect(proxyRoutesSection).toContainText('/rabbitmq/dev-cms');

  const servicesSection = page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Discovered services' }) });
  await expect(servicesSection).toContainText('mysql');
  await expect(servicesSection).toContainText('backend-mongodb');
  await expect(servicesSection).toContainText('redis-master');
  await expect(servicesSection).toContainText('rabbitmq');
  await expect(servicesSection).toContainText('postgresql');
  await expect(servicesSection).toContainText('memcached');

  const adminUISection = page
    .locator('section')
    .filter({ has: page.getByRole('heading', { name: 'Application admin UI' }) });
  await expect(adminUISection).toContainText('phpMyAdmin');
  await expect(adminUISection).toContainText('Mongo Express');
  await expect(adminUISection).toContainText('RabbitMQ Management');
});

test('metadata labels and annotations wrap long keys and values without horizontal overflow', async ({
  page,
}) => {
  await mockGateway(page);

  await page.goto(`${appURL}/env/dev-cms`);

  const labels = page.getByTestId('metadata-labels');
  const annotations = page.getByTestId('metadata-annotations');

  await expect(labels.getByText('app.kubernetes.io/managed-by')).toBeVisible();
  await expect(labels.getByText('helm.toolkit.fluxcd.io/namespace')).toBeVisible();
  await expect(
    labels.getByText(
      'very.long.kubernetes.io/label-key-that-should-wrap-without-overlapping-values',
    ),
  ).toBeVisible();
  await expect(
    labels.getByText('very-long-label-value-that-should-wrap-safely-without-horizontal-overflow'),
  ).toBeVisible();
  await expect(
    annotations.getByText(
      'very.long.kubernetes.io/annotation-key-that-should-wrap-without-overlapping-values',
    ),
  ).toBeVisible();
  await expect(
    annotations.getByText(
      'very-long-annotation-value-that-should-wrap-safely-without-horizontal-overflow',
    ),
  ).toBeVisible();

  for (const locator of [labels, annotations]) {
    const hasHorizontalOverflow = await locator.evaluate(
      (element) => element.scrollWidth > element.clientWidth,
    );
    expect(hasHorizontalOverflow).toBe(false);
  }
});

test('allowed tools without discovered routes are explained and not clickable', async ({
  page,
}) => {
  await mockGateway(page, { proxyRoutes: { 'dev-cms': {} } });

  await page.goto(`${appURL}/env/dev-cms`);

  await expect(
    page.getByText('No route-backed admin tools were discovered for this environment.'),
  ).toBeVisible();
  await expect(
    page.getByText(
      'This tool is allowed by your role, but no service route was discovered in this environment.',
    ),
  ).toBeVisible();
  await expect(page.getByText('Missing routes: RabbitMQ')).toBeVisible();
  await expect(page.getByText('No proxy routes available.')).toBeVisible();
  await expect(page.getByText('No admin UI services discovered.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open MySQL' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open MongoDB' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open RabbitMQ' })).toHaveCount(0);
});

test('route-backed tools are hidden when RBAC forbids them', async ({ page }) => {
  await mockGateway(page, {
    permissions: permissionsFor(['logs']),
  });

  await page.goto(`${appURL}/env/dev-cms`);

  await expect(page.getByText('You are not allowed to access any discovered tools.')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Open MySQL' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Open MongoDB' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Open RabbitMQ' })).toHaveCount(0);
});

test('empty services, routes, and admin UIs use distinct empty states', async ({ page }) => {
  await mockGateway(page, {
    services: [],
    proxyRoutes: { 'dev-cms': {} },
  });

  await page.goto(`${appURL}/env/dev-cms`);

  await expect(page.getByText('No database services discovered.')).toBeVisible();
  await expect(page.getByText('No proxy routes available.')).toBeVisible();
  await expect(page.getByText('No admin UI services discovered.')).toBeVisible();
});

test('unknown environment shows not found state without redirecting', async ({ page }) => {
  await mockGateway(page, { environments: [] });
  await page.route('**/api/environments/missing-cms/**', async (route) => {
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'not found' }),
    });
  });

  await page.goto(`${appURL}/env/missing-cms`);

  await expect(page).toHaveURL(/\/env\/missing-cms$/);
  await expect(page.getByRole('heading', { name: 'Environment not found' })).toBeVisible();
  await expect(
    page.getByText('Environment missing-cms does not exist or is no longer available.'),
  ).toBeVisible();

  await page.getByRole('main').getByRole('link', { name: 'Back to environments' }).click();
  await expect(page).toHaveURL(/\/environments$/);
});

test('pod logs 403 shows readable access restriction', async ({ page }) => {
  await mockGateway(page, { podsStatus: 403 });

  await page.goto(`${appURL}/env/dev-cms`);

  await expect(page.getByText('Access restricted: pod logs require admin role.')).toBeVisible();
});

test('tool launch shows forbidden message for 403 proxy response', async ({ page }) => {
  await mockGateway(page);
  await page.route('**/proxy/mysql/dev-cms', async (route) => {
    await route.fulfill({
      status: 403,
      contentType: 'application/json',
      body: '{"error":"forbidden"}',
    });
  });

  await page.goto(`${appURL}/env/dev-cms`);
  await page.getByRole('button', { name: 'Open MySQL', exact: true }).click();

  await expect(page.getByText('You do not have access to this tool or environment.')).toBeVisible();
});

test('tool launch shows missing route message for 404 proxy response', async ({ page }) => {
  await mockGateway(page);
  await page.route('**/proxy/mysql/dev-cms', async (route) => {
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: '{"error":"route not discovered"}',
    });
  });

  await page.goto(`${appURL}/env/dev-cms`);
  await page.getByRole('button', { name: 'Open MySQL', exact: true }).click();

  await expect(
    page.getByText('No discovered route exists for this tool in this environment.'),
  ).toBeVisible();
});

test('tool launch shows upstream unavailable message for 502 and 503 proxy responses', async ({
  page,
}) => {
  await mockGateway(page);
  let status = 502;
  await page.route('**/proxy/mysql/dev-cms', async (route) => {
    await route.fulfill({
      status,
      contentType: 'application/json',
      body: '{"error":"upstream service unavailable"}',
    });
  });

  await page.goto(`${appURL}/env/dev-cms`);
  await page.getByRole('button', { name: 'Open MySQL', exact: true }).click();
  await expect(
    page.getByText('The route exists, but the upstream service is unavailable.'),
  ).toBeVisible();

  status = 503;
  await page.getByRole('button', { name: 'Open MySQL', exact: true }).click();
  await expect(
    page.getByText('The route exists, but the upstream service is unavailable.'),
  ).toBeVisible();
});
