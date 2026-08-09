import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

const navItems = [
  {
    section: 'environments',
    path: '/environments',
    label: /Environments/,
    heading: 'Environment Portal',
  },
  { section: 'admin-ui', path: '/admin-uis', label: /Admin UIs/, heading: 'Admin UIs' },
  { section: 'databases', path: '/databases', label: /Databases/, heading: 'Databases' },
  { section: 'queues', path: '/queues', label: /Queues/, heading: 'Queues' },
  { section: 'metrics', path: '/metrics', label: /Metrics/, heading: 'Metrics' },
  { section: 'settings', path: '/settings', label: /Settings/, heading: 'Settings' },
];

async function activeSections(page: Page) {
  try {
    return await page
      .locator('nav a[aria-current="page"]')
      .evaluateAll((links) => links.map((link) => link.getAttribute('data-nav-section')));
  } catch {
    // evaluateAll throws "Execution context was destroyed" during mid-poll navigations;
    // returning [] causes expect.poll to retry rather than abort the test.
    return [];
  }
}

async function expectOnlyActive(page: Page, section: string) {
  await expect.poll(() => activeSections(page)).toEqual([section]);
}

async function expectTopmostClickable(page: Page, section: string) {
  const link = page.locator(`nav a[data-nav-section="${section}"]`);
  await expect(link).toBeVisible();

  const isTopmost = await link.evaluate((element) => {
    const rect = element.getBoundingClientRect();
    const x = rect.left + rect.width / 2;
    const y = rect.top + rect.height / 2;
    const topElement = document.elementFromPoint(x, y);
    return (
      topElement === element ||
      Boolean(
        topElement?.closest(`a[data-nav-section="${element.getAttribute('data-nav-section')}"]`),
      )
    );
  });

  expect(isTopmost, `${section} nav item should not be covered by an overlay`).toBe(true);
}

async function expectNoBlockingOverlays(page: Page) {
  const overlays = await page.evaluate(() => {
    const overlayDiagnostics = (
      window as typeof window & {
        __envPortalOverlays?: () => Array<{
          display: string;
          opacity: string;
          pointerEvents: string;
          visibility: string;
        }>;
      }
    ).__envPortalOverlays;

    if (typeof overlayDiagnostics !== 'function') {
      return [];
    }

    return overlayDiagnostics().filter((overlay) => {
      const opacity = Number.parseFloat(overlay.opacity || '1');
      const visuallyHidden =
        overlay.display === 'none' || overlay.visibility === 'hidden' || opacity === 0;
      return visuallyHidden && overlay.pointerEvents !== 'none';
    });
  });

  expect(overlays).toEqual([]);
}

async function mockGatewayApi(page: Page) {
  const environments = [
    {
      name: 'kan-1733',
      labels: { 'envpilot.io/environment': 'true', 'envpilot.io/team': 'platform' },
      annotations: {},
      createdAt: '2026-05-28T00:00:00Z',
    },
  ];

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
    });
  });
  await page.route('**/api/environments', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify(environments) });
  });
  await page.route('**/api/environments/health', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify([
        {
          environment: 'kan-1733',
          status: 'healthy',
          message: 'ready',
          components: {},
          updatedAt: '2026-05-28T00:00:00Z',
        },
      ]),
    });
  });
  await page.route('**/api/environments/*/services', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/environments/*/health', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        environment: 'kan-1733',
        status: 'healthy',
        message: 'ready',
        components: {},
        updatedAt: '2026-05-28T00:00:00Z',
      }),
    });
  });
  await page.route('**/api/environments/*/admin-ui', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/environments/*/logs/pods', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/proxy/routes', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify({}) });
  });
  await page.route('**/api/admin-uis', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/databases', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/queues', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/services', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/discovery/diagnostics', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok' },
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
        updatedAt: '2026-05-28T00:00:00Z',
      }),
    });
  });
  await page.route('**/api/operational/status', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok' },
        environments: { count: 1 },
        proxyRoutes: { active: 0 },
        sessions: { active: 1, mysql: 0, mongo: 0 },
        websockets: { active: 0 },
        auth: { enabled: false, provider: 'disabled', status: 'disabled' },
        updatedAt: '2026-05-28T00:00:00Z',
      }),
    });
  });
}

test.beforeEach(async ({ page }) => {
  await mockGatewayApi(page);
  await page.goto(appURL);
  await expect(page.getByText('Environment Portal').first()).toBeVisible();
});

test('sidebar links are topmost clickable and activate the matching section', async ({ page }) => {
  await expectOnlyActive(page, 'environments');
  await expectNoBlockingOverlays(page);

  await page.goto(`${appURL}/metrics`);
  await expectOnlyActive(page, 'metrics');

  for (const item of navItems) {
    await expectTopmostClickable(page, item.section);
    await page.locator(`nav a[data-nav-section="${item.section}"]`).click();

    await expect.poll(() => new URL(page.url()).pathname).toBe(item.path);
    await expect.poll(() => new URL(page.url()).hash).toBe('');

    await expectOnlyActive(page, item.section);
    await expect(page.getByRole('heading', { name: item.heading }).first()).toBeVisible();
    await expect(page.locator(`nav a[data-nav-section="${item.section}"]`)).toContainText(
      item.label,
    );
    await expectNoBlockingOverlays(page);
  }
});

test('clicking Environments stays on /environments and does not highlight Metrics', async ({
  page,
}) => {
  await page.goto(`${appURL}/metrics`);
  await expectOnlyActive(page, 'metrics');

  await page.locator('nav a[data-nav-section="environments"]').click();

  await expect.poll(() => new URL(page.url()).pathname).toBe('/environments');
  await expectOnlyActive(page, 'environments');
  await expect(page.locator('nav a[data-nav-section="metrics"]')).not.toHaveAttribute(
    'aria-current',
    'page',
  );
});

test('dynamic environment routes keep only Environments active', async ({ page }) => {
  await page.goto(`${appURL}/env/kan-1733`);

  await expectOnlyActive(page, 'environments');
  await expectNoBlockingOverlays(page);
});
