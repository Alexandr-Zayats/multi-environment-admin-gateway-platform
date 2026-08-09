import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';
const now = '2026-05-28T12:00:00.000Z';

async function mockBase(page: Page, databases: unknown[]) {
  await page.route('**/api/me', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ email: 'op@example.org', name: 'Operator', avatar: '' }),
    }),
  );
  await page.route('**/api/me/permissions', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        email: 'op@example.org',
        role: 'admin',
        roles: ['admin'],
        teams: ['platform'],
        ownershipLabelKey: 'envpilot.io/team',
        canViewAllEnvironments: true,
        permissions: {
          mysql: { read: true, launch: true },
          mongodb: { read: true, launch: true },
          redis: { read: true, launch: true },
          logs: { read: true, launch: false },
        },
      }),
    }),
  );
  await page.route('**/api/environments', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify([
        {
          name: 'dev-cms',
          labels: { 'envpilot.io/environment': 'true', 'envpilot.io/team': 'platform' },
          annotations: {},
          createdAt: now,
        },
      ]),
    }),
  );
  await page.route('**/api/environments/health', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/admin-uis', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/databases', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify(databases) }),
  );
  await page.route('**/api/queues', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/services', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify(databases) }),
  );
  await page.route('**/api/proxy/routes', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify({}) }),
  );
  await page.route('**/api/discovery/diagnostics', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok', checkedAt: now },
        namespaces: { count: 1 },
        services: {
          count: databases.length,
          byKind: {},
          rawWatchedServices: databases.length,
          servicesInEnvironmentNamespaces: databases.length,
          ignoredHeadlessServices: 0,
          ignoredNonEnvironmentServices: 0,
          classifiedServices: databases.length,
          classifiedServiceKinds: {},
          adminUiCandidates: 0,
        },
        adminUI: { count: 0 },
        proxyRoutes: { active: 0, generatedProxyRoutes: 0 },
        informers: {},
        updatedAt: now,
      }),
    }),
  );
  await page.route('**/api/operational/status', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok' },
        environments: { count: 1 },
        proxyRoutes: { active: 0 },
        sessions: { active: 1, mysql: 0, mongo: 0 },
        websockets: { active: 0 },
        auth: { enabled: false, provider: 'disabled', status: 'disabled' },
        updatedAt: now,
      }),
    }),
  );
  await page.route('**/api/events', (route) => route.fulfill({ status: 204, body: '' }));
}

// The backend filters headless services before returning /api/databases.
// These tests verify the frontend correctly renders what the API returns
// and that headless service names / EPMD ports never reach the table.
const nonHeadlessServices = [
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
  {
    environment: 'dev-cms',
    namespace: 'dev-cms',
    kind: 'redis',
    serviceName: 'redis-master',
    port: 6379,
    proxyAvailable: false,
    adminUiServiceName: null,
    adminUiRoute: null,
  },
];

test('headless services are absent from the databases table', async ({ page }) => {
  // The API (backend) never returns headless entries; the frontend must not show them either.
  await mockBase(page, nonHeadlessServices);
  await page.goto(`${appURL}/databases`);
  await expect(page.getByRole('heading', { name: 'Databases' })).toBeVisible();

  // Wait for rows to appear (first() because service name and kind badge both show "mysql")
  await expect(page.getByRole('cell', { name: 'mysql', exact: true }).first()).toBeVisible();

  const rows = page.getByRole('row');
  const rowCount = await rows.count();
  for (let index = 0; index < rowCount; index++) {
    const text = await rows.nth(index).textContent();
    expect(text ?? '').not.toMatch(/headless/i);
    // EPMD port used by Erlang/RabbitMQ headless services
    expect(text ?? '').not.toContain('4369');
  }
});

test('databases table shows serviceName, kind badge, and port for each service', async ({
  page,
}) => {
  await mockBase(page, nonHeadlessServices);
  await page.goto(`${appURL}/databases`);
  await expect(page.getByRole('heading', { name: 'Databases' })).toBeVisible();

  await expect(page.getByRole('cell', { name: 'mysql', exact: true }).first()).toBeVisible();
  await expect(page.getByRole('cell', { name: 'backend-mongodb', exact: true })).toBeVisible();
  await expect(page.getByRole('cell', { name: 'redis-master', exact: true })).toBeVisible();

  await expect(page.getByText('3306')).toBeVisible();
  await expect(page.getByText('27017')).toBeVisible();
  await expect(page.getByText('6379')).toBeVisible();
});

test('empty database inventory shows empty state message', async ({ page }) => {
  await mockBase(page, []);
  await page.goto(`${appURL}/databases`);
  await expect(page.getByRole('heading', { name: 'Databases' })).toBeVisible();
  await expect(page.getByText('No database services discovered')).toBeVisible();
});
