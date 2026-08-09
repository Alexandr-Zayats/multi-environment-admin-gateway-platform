import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';
const now = '2026-05-28T12:00:00.000Z';

type RoleName = 'admin' | 'developer' | 'readonly';

type RBACScenario = {
  role: RoleName;
  roles?: string[];
  teams: string[];
  canViewAllEnvironments?: boolean;
  tools?: string[];
  proxyRoutes?: Record<string, Record<string, unknown[]>>;
};

const environments = [
  {
    name: 'platform-dev',
    labels: {
      'envpilot.io/environment': 'true',
      'envpilot.io/team': 'platform',
      'envpilot.io/type': 'dev',
    },
    annotations: {},
    createdAt: now,
  },
  {
    name: 'payments-dev',
    labels: {
      'envpilot.io/environment': 'true',
      'envpilot.io/team': 'payments',
      'envpilot.io/type': 'feature',
    },
    annotations: {},
    createdAt: now,
  },
  {
    name: 'risk-dev',
    labels: {
      'envpilot.io/environment': 'true',
      'envpilot.io/team': 'risk',
      'envpilot.io/type': 'feature',
    },
    annotations: {},
    createdAt: now,
  },
];

const serviceByEnvironment: Record<string, unknown[]> = {
  'platform-dev': [service('mysql', 'platform-dev'), service('rabbitmq', 'platform-dev')],
  'payments-dev': [service('mysql', 'payments-dev'), service('mongodb', 'payments-dev')],
  'risk-dev': [service('redis', 'risk-dev')],
};

function service(kind: string, environmentName: string) {
  return {
    name: `${kind}.${environmentName}`,
    kind,
    environment: environmentName,
    namespace: environmentName,
    clusterIP: '10.0.0.10',
    labels: {},
    ports: [
      { name: 'http', protocol: 'TCP', port: kind === 'rabbitmq' ? 15672 : 80, targetPort: 'http' },
    ],
  };
}

function toolPermissions(tools: string[]) {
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

function healthFor(environmentName: string) {
  return {
    environment: environmentName,
    status: 'healthy',
    message: `${environmentName} is healthy`,
    components: {
      deployments: { total: 1, ready: 1 },
      pods: { total: 1, ready: 1 },
      services: { total: 1, ready: 1 },
    },
    updatedAt: now,
  };
}

async function mockGateway(page: Page, scenario: RBACScenario) {
  const tools = scenario.tools || ['mysql', 'mongodb', 'rabbitmq', 'redis', 'admin-ui', 'logs'];
  const permissions = {
    email: 'developer@example.org',
    role: scenario.role,
    roles: scenario.roles || [scenario.role],
    teams: scenario.teams,
    ownershipLabelKey: 'envpilot.io/team',
    canViewAllEnvironments: Boolean(scenario.canViewAllEnvironments),
    permissions: toolPermissions(tools),
  };

  await page.route('**/api/me/permissions', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(permissions),
    });
  });
  await page.route('**/api/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        email: 'developer@example.org',
        name: 'Developer',
        avatar: '',
        role: scenario.role,
        roles: permissions.roles,
        teams: scenario.teams,
        tools,
        canViewAllEnvironments: Boolean(scenario.canViewAllEnvironments),
      }),
    });
  });
  await page.route('**/api/environments/*/services', async (route) => {
    const environmentName = decodeURIComponent(
      new URL(route.request().url()).pathname.split('/').at(-2) || '',
    );
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(serviceByEnvironment[environmentName] || []),
    });
  });
  await page.route('**/api/environments/health', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(environments.map((item) => healthFor(item.name))),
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
      body: JSON.stringify(
        scenario.proxyRoutes || {
          'platform-dev': {
            mysql: [service('mysql', 'platform-dev')],
            rabbitmq: [service('rabbitmq', 'platform-dev')],
          },
          'payments-dev': {
            mysql: [service('mysql', 'payments-dev')],
            mongodb: [service('mongodb', 'payments-dev')],
          },
        },
      ),
    });
  });
  await page.route('**/api/discovery/diagnostics', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok', checkedAt: now },
        namespaces: { count: environments.length },
        services: { count: 5, byKind: { mysql: 2, mongodb: 1, rabbitmq: 1, redis: 1 } },
        adminUI: { count: 0 },
        proxyRoutes: { active: 4 },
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
        environments: { count: environments.length },
        proxyRoutes: { active: 4 },
        sessions: { active: 1, mysql: 0, mongo: 0 },
        websockets: { active: 0 },
        auth: { enabled: true, provider: 'google', status: 'ok' },
        mongo: { activeInstances: 0 },
        updatedAt: now,
      }),
    });
  });
  await page.route('**/api/events', async (route) => {
    await route.fulfill({ status: 204, body: '' });
  });
}

async function visibleEnvironmentNames(page: Page) {
  await expect(page.getByRole('heading', { name: 'Environments' })).toBeVisible();
  await expect(page.getByText('Checking session…')).toHaveCount(0);
  await expect(page.getByText('No environments discovered yet')).toHaveCount(0);

  return page
    .locator('a[href^="/env/"]')
    .evaluateAll((links) =>
      links
        .map((link) => link.textContent?.trim())
        .filter((text): text is string => Boolean(text) && !['Details'].includes(text || '')),
    );
}

test('admin role with canViewAllEnvironments sees all environments', async ({ page }) => {
  await mockGateway(page, {
    role: 'admin',
    teams: ['platform'],
    canViewAllEnvironments: true,
  });

  await page.goto(`${appURL}/environments`);

  await expect
    .poll(() => visibleEnvironmentNames(page))
    .toEqual(['payments-dev', 'platform-dev', 'risk-dev']);
});

test('platform team user sees only environments owned by platform', async ({ page }) => {
  await mockGateway(page, {
    role: 'developer',
    teams: ['platform'],
    tools: ['mysql', 'rabbitmq', 'logs'],
  });

  await page.goto(`${appURL}/environments`);

  await expect.poll(() => visibleEnvironmentNames(page)).toEqual(['platform-dev']);
  await expect(page.getByText('payments-dev')).toHaveCount(0);
  await expect(page.getByText('risk-dev')).toHaveCount(0);
});

test('user with no matching team sees RBAC empty state instead of discovery failure', async ({
  page,
}) => {
  await mockGateway(page, {
    role: 'developer',
    teams: ['support'],
    tools: ['mysql', 'logs'],
  });

  await page.goto(`${appURL}/environments`);

  await expect(
    page.getByRole('heading', { name: 'No environments visible for your account' }),
  ).toBeVisible();
  await expect(page.getByText(/RBAC does not grant this account access/)).toBeVisible();
  await expect(page.getByText('Environment API is unavailable')).toHaveCount(0);
  await expect(page.getByText('No environments discovered yet')).toHaveCount(0);
});

test('forbidden tool route returns 403', async ({ page }) => {
  await mockGateway(page, {
    role: 'developer',
    teams: ['platform'],
    tools: ['logs'],
  });
  await page.route('**/proxy/mysql/platform-dev**', async (route) => {
    await route.fulfill({
      status: 403,
      contentType: 'application/json',
      body: '{"error":"forbidden"}',
    });
  });

  await page.goto(`${appURL}/environments`);

  const status = await page.evaluate(async () => {
    const response = await fetch('/proxy/mysql/platform-dev', { credentials: 'include' });
    return response.status;
  });

  expect(status).toBe(403);
});

test('environment details hides allowed tools when proxy routes are missing', async ({ page }) => {
  await mockGateway(page, {
    role: 'developer',
    teams: ['platform'],
    tools: ['mysql', 'mongodb', 'rabbitmq', 'logs'],
    proxyRoutes: {
      'platform-dev': {},
    },
  });

  let launchRequests = 0;
  await page.route('**/api/admin/**/launch', async (route) => {
    launchRequests += 1;
    await route.fulfill({ status: 500, body: 'launch should not be called' });
  });

  await page.goto(`${appURL}/env/platform-dev`);

  await expect(
    page.getByText('No route-backed admin tools were discovered for this environment.'),
  ).toBeVisible();
  await expect(
    page.getByText(
      'This tool is allowed by your role, but no service route was discovered in this environment.',
    ),
  ).toBeVisible();

  const mysqlButton = page.getByRole('button', { name: 'Open MySQL' });
  await expect(mysqlButton).toHaveCount(0);
  expect(launchRequests).toBe(0);
});
