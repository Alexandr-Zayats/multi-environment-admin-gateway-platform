/**
 * Complementary suite for /env/[name] page.
 * Covers: health counts display, pod logs widget, URL stability.
 * For tool/route/not-found scenarios see environment-details.spec.ts.
 */
import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';
const now = '2026-05-28T12:00:00.000Z';

const environment = {
  name: 'dev-cms',
  labels: {
    'envpilot.io/environment': 'true',
    'envpilot.io/team': 'platform',
  },
  annotations: {},
  createdAt: now,
};

async function mockGateway(page: Page) {
  await page.route('**/api/me', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({ email: 'operator@example.org', name: 'Operator', avatar: '' }),
    }),
  );
  await page.route('**/api/me/permissions', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        email: 'operator@example.org',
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
          'admin-ui': { read: true, launch: true },
          logs: { read: true, launch: false },
        },
      }),
    }),
  );
  await page.route('**/api/environments', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify([environment]),
    }),
  );
  await page.route('**/api/environments/health', (route) =>
    route.fulfill({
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
    }),
  );
  await page.route('**/api/environments/dev-cms/health', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        environment: 'dev-cms',
        status: 'healthy',
        message: 'dev-cms is healthy',
        components: {
          deployments: { total: 12, ready: 12 },
          pods: { total: 18, ready: 18 },
          services: { total: 8, ready: 8 },
        },
        updatedAt: now,
      }),
    }),
  );
  await page.route('**/api/environments/dev-cms/services', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/environments/dev-cms/admin-ui', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );
  await page.route('**/api/environments/dev-cms/logs/pods', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify([
        { name: 'api-abc123', phase: 'Running', containers: [{ name: 'api', ready: true }] },
        { name: 'worker-xyz456', phase: 'Running', containers: [{ name: 'worker', ready: true }] },
      ]),
    }),
  );
  await page.route('**/api/proxy/routes', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify({ 'dev-cms': {} }) }),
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
  await page.route('**/api/discovery/diagnostics', (route) =>
    route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok', checkedAt: now },
        namespaces: { count: 1 },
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
        environments: { count: 1 },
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

test('URL stays at /env/dev-cms without redirect', async ({ page }) => {
  await mockGateway(page);
  await page.goto(`${appURL}/env/dev-cms`);
  await expect(page).toHaveURL(/\/env\/dev-cms$/);
  await expect(page.getByText('dev-cms').first()).toBeVisible();
});

test('health grid shows ready/total counts for deployments and pods', async ({ page }) => {
  await mockGateway(page);
  await page.goto(`${appURL}/env/dev-cms`);

  // HealthComponentGrid renders "<ready>/<total>" for each component
  await expect(page.getByText('12/12')).toBeVisible();
  await expect(page.getByText('18/18')).toBeVisible();
  await expect(page.getByText('8/8')).toBeVisible();
});

test('pod logs widget renders pod selector and Start stream button', async ({ page }) => {
  await mockGateway(page);
  await page.goto(`${appURL}/env/dev-cms`);

  // Pod selector — rendered as a <select> labelled "Pod"
  const podLabel = page.getByText('Pod', { exact: true });
  await expect(podLabel).toBeVisible();

  const podSelect = page.locator('select').first();
  await expect(podSelect).toBeVisible();

  // Start stream button — enabled when canRead=true and a pod is selected
  const startButton = page.getByRole('button', { name: 'Start stream' });
  await expect(startButton).toBeVisible();
});

test('non-existent environment shows not-found state at original URL', async ({ page }) => {
  await mockGateway(page);
  await page.route('**/api/environments/missing-env/**', (route) =>
    route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'not found' }),
    }),
  );
  // Override environments list to exclude missing-env so it's truly unknown
  await page.unroute('**/api/environments');
  await page.route('**/api/environments', (route) =>
    route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) }),
  );

  await page.goto(`${appURL}/env/missing-env`);
  await expect(page).toHaveURL(/\/env\/missing-env$/);
  await expect(page.getByRole('heading', { name: 'Environment not found' })).toBeVisible();
  await expect(page.getByText(/missing-env/)).toBeVisible();

  await page.getByRole('main').getByRole('link', { name: 'Back to environments' }).click();
  await expect(page).toHaveURL(/\/environments$/);
});

test('Healthy status badge shows on the detail page', async ({ page }) => {
  await mockGateway(page);
  await page.goto(`${appURL}/env/dev-cms`);
  await expect(page.getByText('Healthy')).toBeVisible();
});
