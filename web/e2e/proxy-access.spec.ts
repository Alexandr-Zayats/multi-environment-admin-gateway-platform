import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';
const now = '2026-05-28T12:00:00.000Z';

async function mockBase(page: Page) {
  await page.route('**/api/environments', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/environments/health', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/environments/*/services', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/proxy/routes', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify({}) }),
  );
  await page.route('**/api/databases', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/queues', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/services', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/discovery/diagnostics', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok', checkedAt: now },
        namespaces: { count: 0 },
        services: {
          count: 0,
          byKind: {},
          rawWatchedServices: 0,
          servicesInEnvironmentNamespaces: 0,
          ignoredHeadlessServices: 0,
          ignoredNonEnvironmentServices: 0,
          classifiedServices: 0,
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
        environments: { count: 0 },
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

const adminAdminUIs = [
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
];

const restrictedAdminUIs = [
  {
    ...adminAdminUIs[0],
    launchAllowed: false,
    forbiddenReason: 'Access restricted: contact platform team',
  },
];

test.describe('Proxy access control — Admin UIs page', () => {
  test('admin role: Open renders as a link pointing to the proxy route', async ({ page }) => {
    await mockBase(page);
    await page.route('**/api/me', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          email: 'admin@example.org',
          name: 'Admin User',
          avatar: '',
          role: 'admin',
          roles: ['admin'],
          teams: ['platform'],
        }),
      }),
    );
    await page.route('**/api/me/permissions', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          email: 'admin@example.org',
          role: 'admin',
          roles: ['admin'],
          teams: ['platform'],
          ownershipLabelKey: 'envpilot.io/team',
          canViewAllEnvironments: true,
          permissions: {
            mysql: { read: true, launch: true },
            mongodb: { read: true, launch: true },
            rabbitmq: { read: true, launch: true },
            redis: { read: true, launch: true },
            logs: { read: true, launch: false },
          },
        }),
      }),
    );
    await page.route('**/api/admin-uis', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify(adminAdminUIs),
      }),
    );

    await page.goto(`${appURL}/admin-uis`);
    await expect(page.getByRole('cell', { name: 'Mongo Express', exact: true })).toBeVisible();

    // Open must be a link (not a disabled button) for unrestricted routes
    const openLinks = page.getByRole('link', { name: 'Open' });
    await expect(openLinks.first()).toBeVisible();
    await expect(page.getByRole('button', { name: 'Open' })).toHaveCount(0);

    // Link href should point to the proxy path
    const href = await openLinks.first().getAttribute('href');
    expect(href).toMatch(/\/proxy\/mongodb\/dev-cms/);
  });

  test('developer role: Open is disabled with forbidden tooltip when launchAllowed=false', async ({
    page,
  }) => {
    await mockBase(page);
    await page.route('**/api/me', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          email: 'dev@example.org',
          name: 'Developer',
          avatar: '',
          role: 'developer',
          roles: ['developer'],
          teams: ['dot'],
        }),
      }),
    );
    await page.route('**/api/me/permissions', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify({
          email: 'dev@example.org',
          role: 'developer',
          roles: ['developer'],
          teams: ['dot'],
          ownershipLabelKey: 'envpilot.io/team',
          canViewAllEnvironments: false,
          permissions: {
            mysql: { read: false, launch: false },
            mongodb: { read: false, launch: false },
            rabbitmq: { read: false, launch: false },
            redis: { read: false, launch: false },
            logs: { read: false, launch: false },
          },
        }),
      }),
    );
    await page.route('**/api/admin-uis', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify(restrictedAdminUIs),
      }),
    );

    await page.goto(`${appURL}/admin-uis`);
    await expect(page.getByRole('cell', { name: 'Mongo Express', exact: true })).toBeVisible();

    const openButton = page.getByRole('button', { name: 'Open' });
    await expect(openButton).toBeDisabled();
    await expect(openButton).toHaveAttribute('title', 'Access restricted: contact platform team');
    // No link version should exist when launch is forbidden
    await expect(page.getByRole('link', { name: 'Open' })).toHaveCount(0);
  });

  test('mixed inventory: restricted and unrestricted routes coexist correctly', async ({
    page,
  }) => {
    await mockBase(page);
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
            logs: { read: true, launch: false },
          },
        }),
      }),
    );
    await page.route('**/api/admin-uis', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify([
          adminAdminUIs[1], // mysql — unrestricted
          restrictedAdminUIs[0], // mongodb — restricted
        ]),
      }),
    );

    await page.goto(`${appURL}/admin-uis`);
    await expect(page.getByRole('cell', { name: 'phpMyAdmin', exact: true })).toBeVisible();
    await expect(page.getByRole('cell', { name: 'Mongo Express', exact: true })).toBeVisible();

    // MySQL row has an Open link; MongoDB row has a disabled Open button
    await expect(page.getByRole('link', { name: 'Open' })).toHaveCount(1);
    await expect(page.getByRole('button', { name: 'Open' })).toBeDisabled();
  });
});
