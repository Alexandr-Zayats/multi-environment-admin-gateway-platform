import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

async function activeSections(page: Page) {
  return page
    .locator('nav a[aria-current="page"]')
    .evaluateAll((links) => links.map((link) => link.getAttribute('data-nav-section')));
}

async function expectRouteAndActive(page: Page, path: string, section: string) {
  await expect.poll(() => new URL(page.url()).pathname).toBe(path);
  await expect.poll(() => activeSections(page)).toEqual([section]);
}

async function clickNav(page: Page, section: string) {
  await page.locator(`nav a[data-nav-section="${section}"]`).first().click();
}

test.beforeEach(async ({ page }) => {
  await page.goto(`${appURL}/environments`);
  await expect(page.getByText('Environment Portal').first()).toBeVisible();
});

test('clicking Environments stays on /environments', async ({ page }) => {
  await clickNav(page, 'metrics');
  await expectRouteAndActive(page, '/metrics', 'metrics');

  await clickNav(page, 'environments');
  await expectRouteAndActive(page, '/environments', 'environments');
  await expect(page.locator('nav a[data-nav-section="metrics"]')).not.toHaveAttribute(
    'aria-current',
    'page',
  );
});

test('clicking Metrics stays on /metrics', async ({ page }) => {
  await clickNav(page, 'metrics');

  await expectRouteAndActive(page, '/metrics', 'metrics');
  await expect(page.locator('nav a[data-nav-section="environments"]')).not.toHaveAttribute(
    'aria-current',
    'page',
  );
});

test('browser back and forward preserve route and active navigation state', async ({ page }) => {
  await expectRouteAndActive(page, '/environments', 'environments');

  await clickNav(page, 'metrics');
  await expectRouteAndActive(page, '/metrics', 'metrics');

  await page.goBack();
  await expectRouteAndActive(page, '/environments', 'environments');

  await page.goForward();
  await expectRouteAndActive(page, '/metrics', 'metrics');
});

test('polling and health AbortError do not redirect away from the current route', async ({
  page,
}) => {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);

    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      const url =
        typeof input === 'string' ? input : input instanceof Request ? input.url : input.toString();

      if (url.includes('/api/operational/status') || url.includes('/health/kubernetes')) {
        return Promise.reject(new DOMException('The operation was aborted.', 'AbortError'));
      }

      return originalFetch(input, init);
    };
  });

  await page.goto(`${appURL}/metrics`);
  await expectRouteAndActive(page, '/metrics', 'metrics');
  await page.waitForTimeout(500);
  await expectRouteAndActive(page, '/metrics', 'metrics');

  await clickNav(page, 'environments');
  await expectRouteAndActive(page, '/environments', 'environments');
  await page.waitForTimeout(500);
  await expectRouteAndActive(page, '/environments', 'environments');
});
