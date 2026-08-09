import { expect, test, type Page } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

async function pointerTrapCount(page: Page) {
  return page.evaluate(() => {
    const debug = (
      window as typeof window & {
        __envPortalOverlayDebug?: {
          snapshots?: () => Array<{
            opacity: string;
            pointerEvents: string;
            display: string;
            visibility: string;
          }>;
          sanitize?: () => number;
        };
      }
    ).__envPortalOverlayDebug;
    const snapshots = debug?.snapshots?.() || [];

    return snapshots.filter((overlay) => {
      const opacity = Number.parseFloat(overlay.opacity || '1');
      const hidden = overlay.display === 'none' || overlay.visibility === 'hidden' || opacity === 0;
      return hidden && overlay.pointerEvents !== 'none';
    }).length;
  });
}

async function expectNavClickable(page: Page, section: string) {
  const link = page.locator(`nav a[data-nav-section="${section}"]`).first();
  await expect(link).toBeVisible();
  await link.click();
  await expect
    .poll(() => new URL(page.url()).pathname)
    .toBe(section === 'environments' ? '/environments' : `/${section}`);
}

test.beforeEach(async ({ page }) => {
  await page.goto(appURL);
  await expect(page.locator('nav a[data-nav-section="environments"]').first()).toBeVisible();
});

test('overlay debug sanitizer removes pointer traps and navigation remains clickable', async ({
  page,
}) => {
  await page.evaluate(() => {
    const trap = document.createElement('div');
    trap.setAttribute('data-envportal-overlay', 'test-hidden-trap');
    trap.style.position = 'fixed';
    trap.style.inset = '0';
    trap.style.zIndex = '90';
    trap.style.opacity = '0';
    trap.style.pointerEvents = 'auto';
    document.body.appendChild(trap);
  });

  await expect.poll(() => pointerTrapCount(page)).toBe(1);

  const sanitized = await page.evaluate(() => {
    const debug = (
      window as typeof window & {
        __envPortalOverlayDebug?: { sanitize?: () => number; cleanup?: () => void };
      }
    ).__envPortalOverlayDebug;
    return debug?.sanitize?.() || 0;
  });

  expect(sanitized).toBeGreaterThanOrEqual(1);
  await expect.poll(() => pointerTrapCount(page)).toBe(0);

  await expectNavClickable(page, 'metrics');
  await expectNavClickable(page, 'environments');
});

test('route changes cleanup mobile overlays and keep interactions active', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(appURL);

  await page.getByRole('button', { name: 'Open navigation' }).click();
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toBeVisible();

  await page.locator('nav a[data-nav-section="settings"]').last().click();
  await expect.poll(() => new URL(page.url()).pathname).toBe('/settings');
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toHaveCount(0);
  await expect.poll(() => pointerTrapCount(page)).toBe(0);

  await page.getByRole('button', { name: 'Open navigation' }).click();
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toBeVisible();
  await page.mouse.click(380, 24);
  await expect(page.locator('[data-envportal-overlay="mobile-sidebar"]')).toHaveCount(0);
  await expect.poll(() => pointerTrapCount(page)).toBe(0);
});
