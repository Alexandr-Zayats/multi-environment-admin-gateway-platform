import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

async function mockBaseApi(
  page: Page,
  mode: 'empty' | 'populated' | 'rbac-empty' | 'restricted-launch',
) {
  const environments =
    mode === 'rbac-empty'
      ? []
      : [
          {
            name: 'dev-cms',
            labels: { 'envpilot.io/environment': 'true', 'envpilot.io/team': 'platform' },
            annotations: {},
            createdAt: '2026-05-28T00:00:00Z',
          },
        ];
  const adminUIs =
    mode === 'restricted-launch'
      ? [
          {
            environment: 'dev-cms',
            namespace: 'dev-cms',
            tool: 'mongodb',
            kind: 'admin-ui',
            serviceName: 'mongo-express',
            port: 8081,
            scheme: 'http',
            route: '/proxy/mongodb/dev-cms',
            status: 'available',
            launchAllowed: false,
            forbiddenReason: 'Access restricted: contact platform team',
          },
        ]
      : mode === 'populated'
        ? [
            {
              environment: 'dev-cms',
              namespace: 'dev-cms',
              tool: 'mysql',
              kind: 'admin-ui',
              serviceName: 'phpmyadmin',
              port: 80,
              scheme: 'http',
              route: '/proxy/mysql/dev-cms',
              status: 'available',
            },
            {
              environment: 'dev-cms',
              namespace: 'dev-cms',
              tool: 'mongodb',
              kind: 'admin-ui',
              serviceName: 'mongo-express',
              port: 8081,
              scheme: 'http',
              route: '/proxy/mongodb/dev-cms',
              status: 'available',
            },
          ]
        : [];
  const databases =
    mode === 'populated'
      ? [
          {
            environment: 'dev-cms',
            namespace: 'dev-cms',
            kind: 'mysql',
            serviceName: 'mysql',
            port: 3306,
            proxyAvailable: true,
            adminUiServiceName: 'phpmyadmin',
            adminUiRoute: '/proxy/mysql/dev-cms',
          },
          {
            environment: 'dev-cms',
            namespace: 'dev-cms',
            kind: 'mongodb',
            serviceName: 'backend-mongodb',
            port: 27017,
            proxyAvailable: true,
            adminUiServiceName: 'mongo-express',
            adminUiRoute: '/proxy/mongodb/dev-cms',
          },
        ]
      : [];
  const queues =
    mode === 'populated'
      ? [
          {
            environment: 'dev-cms',
            namespace: 'dev-cms',
            kind: 'rabbitmq',
            serviceName: 'rabbitmq',
            port: 5672,
            managementAvailable: true,
            managementRoute: '/rabbitmq/dev-cms',
          },
        ]
      : [];

  await page.route('**/api/me', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ email: 'local@admin-gateway', name: 'Local admin', avatar: '' }),
    });
  });
  await page.route('**/api/me/permissions', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        email: 'local@admin-gateway',
        role: mode === 'rbac-empty' ? 'developer' : 'admin',
        roles: [mode === 'rbac-empty' ? 'developer' : 'admin'],
        teams: mode === 'rbac-empty' ? ['unmatched'] : ['platform'],
        ownershipLabelKey: 'envpilot.io/team',
        canViewAllEnvironments: mode !== 'rbac-empty',
        permissions: {
          mysql: { read: true, launch: true },
          mongodb: { read: true, launch: true },
          rabbitmq: { read: true, launch: true },
          logs: { read: true, launch: false },
        },
      }),
    });
  });
  await page.route('**/api/environments', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify(environments) });
  });
  await page.route('**/api/admin-uis', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify(adminUIs) });
  });
  await page.route('**/api/databases', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify(databases) });
  });
  await page.route('**/api/queues', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify(queues) });
  });
  await page.route('**/api/services', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify([...databases, ...queues]),
    });
  });
  await page.route('**/api/environments/health', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/environments/*/services', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/proxy/routes', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({}) });
  });
  await page.route('**/api/discovery/diagnostics', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok' },
        namespaces: { count: environments.length },
        services: {
          count: databases.length + queues.length,
          byKind: {},
          rawWatchedServices: databases.length + queues.length,
          servicesInEnvironmentNamespaces: databases.length + queues.length,
          ignoredHeadlessServices: 0,
          ignoredNonEnvironmentServices: 0,
          classifiedServices: databases.length + queues.length,
          classifiedServiceKinds: {},
          adminUiCandidates: adminUIs.length,
        },
        adminUI: { count: adminUIs.length },
        proxyRoutes: { active: adminUIs.length, generatedProxyRoutes: adminUIs.length },
        informers: {},
        updatedAt: '2026-05-28T00:00:00Z',
      }),
    });
  });
  await page.route('**/api/operational/status', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok' },
        environments: { count: environments.length },
        proxyRoutes: { active: adminUIs.length },
        sessions: { active: 1, mysql: 0, mongo: 0 },
        websockets: { active: 0 },
        auth: { enabled: false, provider: 'disabled', status: 'disabled' },
        updatedAt: '2026-05-28T00:00:00Z',
      }),
    });
  });
}

test('Admin UIs shows empty and populated inventory states', async ({ page }) => {
  await mockBaseApi(page, 'empty');
  await page.goto(`${appURL}/admin-uis`);
  await expect(page.getByRole('heading', { name: 'Admin UIs' })).toBeVisible();
  await expect(page.getByText('No admin UI routes discovered')).toBeVisible();

  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await mockBaseApi(page, 'populated');
  await page.goto(`${appURL}/admin-uis`);
  await expect(page.getByRole('cell', { name: 'phpMyAdmin', exact: true })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'Mongo Express', exact: true })).toBeVisible();
});

test('Admin UIs disables Open when launch access is restricted', async ({ page }) => {
  await mockBaseApi(page, 'restricted-launch');
  await page.goto(`${appURL}/admin-uis`);

  await expect(page.getByRole('cell', { name: 'Mongo Express', exact: true })).toBeVisible();
  const openButton = page.getByRole('button', { name: 'Open' });
  await expect(openButton).toBeDisabled();
  await expect(openButton).toHaveAttribute('title', 'Access restricted: contact platform team');
  await expect(page.getByRole('link', { name: 'Open' })).toHaveCount(0);
});

test('Databases and Queues render aggregated populated inventory', async ({ page }) => {
  await mockBaseApi(page, 'populated');
  await page.goto(`${appURL}/databases`);
  await expect(page.getByRole('heading', { name: 'Databases' })).toBeVisible();
  await expect(page.getByText('mysql').first()).toBeVisible();
  await expect(page.getByText('backend-mongodb')).toBeVisible();

  await page.goto(`${appURL}/queues`);
  await expect(page.getByRole('heading', { name: 'Queues' })).toBeVisible();
  await expect(page.getByText('rabbitmq').first()).toBeVisible();
});

test('RBAC-empty inventory remains readable and does not look like environment details', async ({
  page,
}) => {
  await mockBaseApi(page, 'rbac-empty');
  await page.goto(`${appURL}/admin-uis`);
  await expect(page.getByRole('heading', { name: 'Admin UIs' })).toBeVisible();
  await expect(page.getByText('No admin UI routes discovered')).toBeVisible();
  await expect(page.getByRole('heading', { name: 'Environment details' })).toHaveCount(0);
});
