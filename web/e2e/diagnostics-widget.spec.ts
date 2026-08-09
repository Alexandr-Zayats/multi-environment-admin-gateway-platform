import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

async function mockDashboard(page: Page, diagnostics: Record<string, unknown>) {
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
          logs: { read: true, launch: false },
        },
      }),
    });
  });
  await page.route('**/api/environments', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify([]) });
  });
  await page.route('**/api/environments/health', async (route) => {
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
  await page.route('**/api/discovery/diagnostics', async (route) => {
    await route.fulfill({ contentType: 'application/json', body: JSON.stringify(diagnostics) });
  });
  await page.route('**/api/operational/status', async (route) => {
    await route.fulfill({
      contentType: 'application/json',
      body: JSON.stringify({
        kubernetes: { enabled: true, available: true, status: 'ok' },
        environments: { count: 0 },
        proxyRoutes: { active: 0 },
        sessions: { active: 1, mysql: 0, mongo: 0 },
        websockets: { active: 0 },
        auth: { enabled: false, provider: 'disabled', status: 'disabled' },
        updatedAt: '2026-05-28T00:00:00Z',
      }),
    });
  });
}

function diagnosticsPayload(overrides: Record<string, unknown> = {}) {
  return {
    kubernetes: { enabled: true, available: true, status: 'ok' },
    namespaces: { count: 1 },
    services: {
      count: 8,
      byKind: { mysql: 2, mongodb: 2, rabbitmq: 1, redis: 1, postgresql: 1, memcached: 1 },
      rawWatchedServices: 18,
      servicesInEnvironmentNamespaces: 18,
      ignoredHeadlessServices: 4,
      ignoredNonEnvironmentServices: 2,
      classifiedServices: 8,
      classifiedServiceKinds: {
        mysql: 2,
        mongodb: 2,
        rabbitmq: 1,
        redis: 1,
        postgresql: 1,
        memcached: 1,
      },
      adminUiCandidates: 3,
    },
    adminUI: { count: 3 },
    proxyRoutes: {
      active: 3,
      generatedProxyRoutes: 3,
      lastProxyRouteCacheRefreshAt: '2026-05-28T00:00:02Z',
      lastProxyRouteUpdateAt: '2026-05-28T00:00:01Z',
      lastSuccessfulRouteGenerationAt: '2026-05-28T00:00:01Z',
    },
    informers: {
      namespaces: {
        synced: true,
        lastSyncAt: '2026-05-28T00:00:00Z',
        lastEventAt: '2026-05-28T00:00:00Z',
      },
      services: {
        synced: true,
        lastSyncAt: '2026-05-28T00:00:00Z',
        lastEventAt: '2026-05-28T00:00:00Z',
      },
      adminUI: {
        synced: true,
        lastSyncAt: '2026-05-28T00:00:00Z',
        lastEventAt: '2026-05-28T00:00:00Z',
      },
    },
    updatedAt: '2026-05-28T00:00:00Z',
    generatedAt: '2026-05-28T00:00:00Z',
    ...overrides,
  };
}

test('diagnostics widget renders raw, classified, and route counts', async ({ page }) => {
  await mockDashboard(page, diagnosticsPayload());
  await page.goto(`${appURL}/environments`);

  await expect(page.getByText('Service discovery pipeline')).toBeVisible();
  await expect(page.getByText('Raw watched')).toBeVisible();
  await expect(page.getByText('In environments')).toBeVisible();
  await expect(page.getByText('Ignored headless')).toBeVisible();
  await expect(page.getByText('Classified', { exact: true })).toBeVisible();
  await expect(
    page.locator('#discovery-diagnostics').getByText('Admin UIs', { exact: true }),
  ).toBeVisible();
  await expect(
    page.locator('#discovery-diagnostics').getByText('Proxy routes', { exact: true }).first(),
  ).toBeVisible();
  await expect(page.getByText('18').first()).toBeVisible();
  await expect(page.getByText(/UI data refreshed:/)).toBeVisible();
  await expect(page.getByText(/Backend diagnostics generated:/)).toBeVisible();
  await expect(page.getByText(/Service informer last event:/)).toBeVisible();
  await expect(page.getByText(/Route cache last refresh:/)).toBeVisible();
  await expect(page.getByText(/Last route generation:/)).toBeVisible();
});

test('diagnostics widget explains classifier and admin UI gaps', async ({ page }) => {
  await mockDashboard(
    page,
    diagnosticsPayload({
      services: {
        count: 0,
        byKind: {},
        rawWatchedServices: 5,
        servicesInEnvironmentNamespaces: 5,
        ignoredHeadlessServices: 0,
        ignoredNonEnvironmentServices: 0,
        classifiedServices: 0,
        classifiedServiceKinds: {},
        adminUiCandidates: 0,
        lastClassifierWarnings: [
          'dev-cms/unknown ignored: classifier did not match labels, name, or ports',
        ],
      },
      adminUI: { count: 0 },
      proxyRoutes: { active: 0, generatedProxyRoutes: 0 },
    }),
  );
  await page.goto(`${appURL}/environments`);

  await expect(
    page.getByText(
      'Services are being watched, but classifier did not match any service labels, names, or ports.',
    ),
  ).toBeVisible();
  await expect(page.getByText('Classifier warnings')).toBeVisible();

  await page.unrouteAll({ behavior: 'ignoreErrors' });
  await mockDashboard(
    page,
    diagnosticsPayload({
      services: {
        count: 3,
        byKind: { mysql: 1, mongodb: 1, rabbitmq: 1 },
        rawWatchedServices: 3,
        servicesInEnvironmentNamespaces: 3,
        ignoredHeadlessServices: 0,
        ignoredNonEnvironmentServices: 0,
        classifiedServices: 3,
        classifiedServiceKinds: { mysql: 1, mongodb: 1, rabbitmq: 1 },
        adminUiCandidates: 0,
      },
      adminUI: { count: 0 },
      proxyRoutes: { active: 0, generatedProxyRoutes: 0 },
    }),
  );
  await page.goto(`${appURL}/environments`);

  await expect(
    page.getByText(
      'Database or queue services are classified, but no HTTP admin UI services were found for route generation.',
    ),
  ).toBeVisible();
});

test('diagnostics widget renders never state for route cache generation', async ({ page }) => {
  await mockDashboard(
    page,
    diagnosticsPayload({
      proxyRoutes: {
        active: 0,
        generatedProxyRoutes: 0,
        lastProxyRouteCacheRefreshAt: '2026-05-28T00:01:00Z',
        lastProxyRouteUpdateAt: '0001-01-01T00:00:00Z',
        lastSuccessfulRouteGenerationAt: '0001-01-01T00:00:00Z',
      },
    }),
  );
  await page.goto(`${appURL}/environments`);

  await expect(page.getByText('Route cache last update: Never')).toBeVisible();
  await expect(page.getByText('Last route generation: Never')).toBeVisible();
});

test('diagnostics widget renders stale informer state separately from UI refresh', async ({
  page,
}) => {
  await mockDashboard(
    page,
    diagnosticsPayload({
      informerLag: { ageSeconds: 700, status: 'stale', thresholdSeconds: 600 },
      informers: {
        services: {
          synced: true,
          status: 'stale',
          lastSyncAt: '2026-05-28T00:00:00Z',
          lastEventAt: '2026-05-28T00:00:00Z',
          lastEventAgeSeconds: 700,
          staleThresholdSeconds: 600,
        },
      },
      generatedAt: new Date().toISOString(),
      updatedAt: new Date().toISOString(),
    }),
  );
  await page.goto(`${appURL}/environments`);

  await expect(page.getByText(/UI data refreshed:/)).toBeVisible();
  await expect(page.getByText(/Service informer last sync:/)).toBeVisible();
  await expect(page.getByText(/Service informer last event:/)).toBeVisible();
  await expect(page.getByText('Status: stale')).toBeVisible();
  await expect(page.getByText('Signal age: 11m ago')).toBeVisible();
});

test('informer cards do not show green when synced informer signal is stale', async ({ page }) => {
  await mockDashboard(
    page,
    diagnosticsPayload({
      informerLag: { ageSeconds: 700, status: 'stale', thresholdSeconds: 600 },
      informers: {
        namespaces: {
          synced: true,
          status: 'ok',
          lastSyncAt: '2026-05-28T00:00:00Z',
          lastEventAt: '2026-05-28T00:00:00Z',
          lastEventAgeSeconds: 700,
          staleThresholdSeconds: 600,
        },
        services: {
          synced: true,
          status: 'ok',
          lastSyncAt: '2026-05-28T00:00:00Z',
          lastEventAt: '2026-05-28T00:00:00Z',
          lastEventAgeSeconds: 1900,
          staleThresholdSeconds: 600,
        },
        adminUI: {
          synced: false,
          status: 'unsynced',
          lastSyncAt: '2026-05-28T00:00:00Z',
          lastEventAt: '2026-05-28T00:00:00Z',
          lastEventAgeSeconds: 0,
          staleThresholdSeconds: 600,
        },
      },
    }),
  );
  await page.goto(`${appURL}/environments`);

  await expect(page.locator('[title="Last event: 11m ago"]')).toHaveClass(/bg-yellow-400/);
  await expect(page.locator('[title="Last event: 31m ago"]')).toHaveClass(/bg-red-400/);
});
