import { expect, test } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

test('diagnostics 404 is shown in the diagnostics card without navigation changes', async ({
  page,
}) => {
  await page.route('**/api/discovery/diagnostics', async (route) => {
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: '{"error":"diagnostics route not found"}',
    });
  });

  await page.goto(`${appURL}/environments`);

  await expect.poll(() => new URL(page.url()).pathname).toBe('/environments');
  await expect(page.locator('nav a[data-nav-section="environments"]')).toHaveAttribute(
    'aria-current',
    'page',
  );
  await expect(page.locator('nav a[data-nav-section="metrics"]')).not.toHaveAttribute(
    'aria-current',
    'page',
  );

  const diagnostics = page.locator('#discovery-diagnostics');
  await expect(diagnostics.getByText('Diagnostics unavailable')).toBeVisible();
  await expect(diagnostics.getByText('HTTP 404')).toBeVisible();
  await expect(diagnostics.getByText('diagnostics route not found')).toBeVisible();
  await expect(diagnostics.getByRole('button', { name: 'Retry diagnostics' })).toBeVisible();
});
