import { expect, test } from '@playwright/test';

const appURL = process.env.E2E_APP_URL || 'http://127.0.0.1:3000';

test('Environments fetch abort stays on Environments and does not activate Metrics', async ({
  page,
}) => {
  await page.addInitScript(() => {
    const originalFetch = window.fetch.bind(window);

    window.fetch = (input: RequestInfo | URL, init?: RequestInit) => {
      const url =
        typeof input === 'string' ? input : input instanceof Request ? input.url : input.toString();

      if (url.includes('/api/environments')) {
        return Promise.reject(new DOMException('The operation was aborted.', 'AbortError'));
      }

      return originalFetch(input, init);
    };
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
  await expect(page.getByText('Environment Portal').first()).toBeVisible();
});
