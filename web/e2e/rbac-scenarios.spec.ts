import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';
const now = '2026-05-28T12:00:00.000Z';

type UserSetup = {
  email: string;
  name: string;
  role: string;
  roles: string[];
  teams: string[];
  canViewAllEnvironments: boolean;
};

async function mockGateway(page: Page, user: UserSetup) {
  const toolPermissions = Object.fromEntries(
    ['mysql', 'mongodb', 'rabbitmq', 'redis', 'admin-ui', 'logs'].map((tool) => [
      tool,
      { read: user.role === 'admin', launch: user.role === 'admin' && tool !== 'logs' },
    ]),
  );

  await page.route('**/api/me', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        email: user.email,
        name: user.name,
        avatar: '',
        role: user.role,
        roles: user.roles,
        teams: user.teams,
      }),
    }),
  );
  await page.route('**/api/me/permissions', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        email: user.email,
        role: user.role,
        roles: user.roles,
        teams: user.teams,
        ownershipLabelKey: 'envpilot.io/team',
        canViewAllEnvironments: user.canViewAllEnvironments,
        permissions: toolPermissions,
      }),
    }),
  );
  await page.route('**/api/environments', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/environments/health', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/admin-uis', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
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
  await page.route('**/api/proxy/routes', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify({}) }),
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
        auth: { enabled: true, provider: 'google', status: 'ok' },
        updatedAt: now,
      }),
    }),
  );
  await page.route('**/api/events', (route) => route.fulfill({ status: 204, body: '' }));
}

const developerUser: UserSetup = {
  email: 'dev@example.org',
  name: 'Developer',
  role: 'developer',
  roles: ['developer'],
  teams: ['dot'],
  canViewAllEnvironments: false,
};

const adminUser: UserSetup = {
  email: 'admin@example.org',
  name: 'Admin',
  role: 'admin',
  roles: ['admin'],
  teams: ['platform'],
  canViewAllEnvironments: true,
};

test.describe('RBAC: Settings page role display', () => {
  test('developer role badge is visible in RBAC diagnostics section', async ({ page }) => {
    await mockGateway(page, developerUser);
    await page.goto(`${appURL}/settings`);

    // Card renders as <section>; scope to the RBAC Diagnostics card
    const rbacCard = page.locator('section').filter({ has: page.getByText('RBAC Diagnostics') });
    await expect(rbacCard.getByText('developer')).toBeVisible();
  });

  test('developer team badge is shown in RBAC diagnostics section', async ({ page }) => {
    await mockGateway(page, developerUser);
    await page.goto(`${appURL}/settings`);

    const rbacCard = page.locator('section').filter({ has: page.getByText('RBAC Diagnostics') });
    await expect(rbacCard.getByText('dot')).toBeVisible();
  });

  test('admin role badge is visible in RBAC diagnostics section', async ({ page }) => {
    await mockGateway(page, adminUser);
    await page.goto(`${appURL}/settings`);

    const rbacCard = page.locator('section').filter({ has: page.getByText('RBAC Diagnostics') });
    await expect(rbacCard.getByText('admin')).toBeVisible();
    await expect(rbacCard.getByText('platform')).toBeVisible();
  });

  test('current session card shows user email', async ({ page }) => {
    await mockGateway(page, developerUser);
    await page.goto(`${appURL}/settings`);
    // Email appears in both sidebar and page content; scope to main to avoid strict mode violation
    await expect(page.locator('main').getByText('dev@example.org')).toBeVisible();
  });
});

test.describe('RBAC: Admin UIs — Open button state by role', () => {
  test('developer sees disabled Open when all routes have launchAllowed=false', async ({
    page,
  }) => {
    await mockGateway(page, developerUser);
    await page.unroute('**/api/admin-uis');
    await page.route('**/api/admin-uis', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify([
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
        ]),
      }),
    );

    await page.goto(`${appURL}/admin-uis`);
    await expect(page.getByRole('cell', { name: 'Mongo Express', exact: true })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Open' })).toBeDisabled();
    await expect(page.getByRole('link', { name: 'Open' })).toHaveCount(0);
  });

  test('admin sees Open as a link for unrestricted routes', async ({ page }) => {
    await mockGateway(page, adminUser);
    await page.unroute('**/api/admin-uis');
    await page.route('**/api/admin-uis', (route) =>
      route.fulfill({
        contentType: 'application/json',
        body: JSON.stringify([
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
        ]),
      }),
    );

    await page.goto(`${appURL}/admin-uis`);
    await expect(page.getByRole('cell', { name: 'phpMyAdmin', exact: true })).toBeVisible();
    await expect(page.getByRole('link', { name: 'Open' })).toBeVisible();
    await expect(page.getByRole('button', { name: 'Open' })).toHaveCount(0);
  });
});
