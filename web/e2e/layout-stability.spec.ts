import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

async function expectStableLayout(page: Page) {
  const metrics = await page.evaluate(() => {
    const doc = document.documentElement;
    const body = document.body;
    const overlayDiagnostics = (
      window as typeof window & {
        __envPortalOverlays?: () => Array<{ opacity: string; pointerEvents: string }>;
      }
    ).__envPortalOverlays;
    const overlays = typeof overlayDiagnostics === 'function' ? overlayDiagnostics() : [];

    return {
      bodyDisplay: getComputedStyle(body).display,
      bodyOverflowX: getComputedStyle(body).overflowX,
      horizontalOverflow: doc.scrollWidth - doc.clientWidth,
      overlays,
    };
  });

  expect(metrics.bodyDisplay).toBe('block');
  expect(metrics.horizontalOverflow).toBeLessThanOrEqual(1);
  expect(
    metrics.overlays.filter(
      (overlay) => overlay.pointerEvents !== 'none' && overlay.opacity === '0',
    ),
  ).toEqual([]);
}

async function clickNav(page: Page, section: string) {
  const link = page.locator(`nav a[data-nav-section="${section}"]`).first();
  await expect(link).toBeVisible();
  await link.click();
}

test.beforeEach(async ({ page }) => {
  await page.goto(appURL);
  await expect(page.locator('nav a[data-nav-section="environments"]').first()).toBeVisible();
});

test('route sections keep stable layers after repeated navigation', async ({ page }) => {
  for (const section of [
    'admin-ui',
    'metrics',
    'databases',
    'queues',
    'settings',
    'environments',
  ]) {
    await clickNav(page, section);
    await page.waitForTimeout(150);
    await expect(page.locator('nav a[aria-current="page"]')).toHaveCount(1);
    await expectStableLayout(page);
  }
});

test('mobile sidebar closes after navigation and does not leave blocking overlays', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(appURL);

  await page.getByRole('button', { name: 'Open navigation' }).click();
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toBeVisible();

  await page.locator('nav a[data-nav-section="admin-ui"]').last().click();
  await expect.poll(() => new URL(page.url()).pathname).toBe('/admin-ui');
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toHaveCount(0);
  await expectStableLayout(page);

  await page.getByRole('button', { name: 'Open navigation' }).click();
  await page.keyboard.press('Escape');
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toHaveCount(0);
  await expectStableLayout(page);
});
