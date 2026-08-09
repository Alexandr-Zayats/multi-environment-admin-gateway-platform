import { ApiError } from './api-client';

export const consoleLaunchTimeoutMs = 60_000;
export const consoleReadyTimeoutMs = 60_000;
export const consoleLaunchTimeoutMessage = 'Console is taking too long to start. Please try again.';

export type LaunchStatus = {
  key: string;
  message: string;
} | null;

export type ConsoleLauncher = (
  environment: string,
  signal?: AbortSignal,
) => Promise<{ url?: string }>;

export type OpenLaunchedConsoleResult = {
  url: string;
  openedInTab: boolean;
};

function resolveConsoleURL(rawUrl: string): string {
  if (!rawUrl.trim()) {
    return rawUrl;
  }

  try {
    return new URL(rawUrl, window.location.origin).toString();
  } catch {
    return rawUrl;
  }
}

function escapeHtml(value: string): string {
  return value
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

function openLoadingTab(environmentName: string): Window | null {
  const tab = window.open('', '_blank');
  if (!tab) {
    return null;
  }

  tab.opener = null;
  tab.document.write(`<!DOCTYPE html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>Starting console...</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body {
      background: #0f172a;
      color: #e2e8f0;
      font-family: ui-sans-serif, system-ui, sans-serif;
      display: flex;
      align-items: center;
      justify-content: center;
      min-height: 100vh;
      padding: 2rem;
    }
    .card { text-align: center; max-width: 420px; width: 100%; }
    .spinner {
      width: 40px;
      height: 40px;
      border: 3px solid #334155;
      border-top-color: #818cf8;
      border-radius: 50%;
      animation: spin 0.9s linear infinite;
      margin: 0 auto 1.5rem;
    }
    @keyframes spin { to { transform: rotate(360deg); } }
    h1 { font-size: 1.125rem; font-weight: 600; color: #f1f5f9; margin-bottom: 0.5rem; }
    .env { font-size: 0.875rem; color: #94a3b8; margin-bottom: 1.5rem; }
    #status {
      font-size: 0.8125rem;
      color: #a5b4fc;
      background: #1e1b4b;
      border: 1px solid #3730a3;
      border-radius: 0.5rem;
      padding: 0.625rem 1rem;
      min-height: 2.5rem;
    }
    .hint { margin-top: 1rem; font-size: 0.75rem; color: #64748b; }
  </style>
</head>
<body>
  <div class="card">
    <div class="spinner"></div>
    <h1>Starting admin console</h1>
    <p class="env">${escapeHtml(environmentName)}</p>
    <div id="status">Initializing...</div>
    <p class="hint">First launch may take up to 60 seconds while the pod starts.</p>
  </div>
</body>
</html>`);
  tab.document.close();
  return tab;
}

function setTabStatus(tab: Window | null, message: string): void {
  if (!tab || tab.closed) {
    return;
  }
  try {
    const el = tab.document.getElementById('status');
    if (el) {
      el.textContent = message;
    }
  } catch {
    // The tab may already have navigated cross-origin or been closed.
  }
}

function setTabError(tab: Window | null, message: string): void {
  if (!tab || tab.closed) {
    return;
  }
  try {
    const el = tab.document.getElementById('status');
    if (el) {
      el.style.color = '#fca5a5';
      el.style.background = '#450a0a';
      el.style.borderColor = '#991b1b';
      el.textContent = message;
    }
  } catch {
    // The tab may already have navigated cross-origin or been closed.
  }
}

export async function launchConsoleWithTimeout<T extends { url?: string }>(
  launcher: (environment: string, signal?: AbortSignal) => Promise<T>,
  environmentName: string,
  timeoutMs = consoleLaunchTimeoutMs,
  timeoutMessage = consoleLaunchTimeoutMessage,
): Promise<T> {
  const controller = new AbortController();
  let timedOut = false;
  const timeoutId = window.setTimeout(() => {
    timedOut = true;
    controller.abort();
  }, timeoutMs);

  try {
    const result = await launcher(environmentName, controller.signal);
    if (!result?.url) {
      throw new Error(timedOut ? timeoutMessage : 'Console launch did not return a URL.');
    }
    return result;
  } catch (error) {
    if (timedOut) {
      throw new Error(timeoutMessage);
    }
    throw error;
  } finally {
    window.clearTimeout(timeoutId);
  }
}

export async function waitForConsoleURLReady(
  url: string,
  timeoutMs = consoleReadyTimeoutMs,
): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  let lastError: unknown;

  while (Date.now() < deadline) {
    try {
      const response = await fetch(url, {
        method: 'GET',
        credentials: 'include',
        cache: 'no-store',
        headers: { Accept: 'text/html,application/json;q=0.9,*/*;q=0.8' },
      });
      if (response.ok || response.status === 405) {
        return;
      }
      lastError = new ApiError(response.status, await response.text());
    } catch (error) {
      lastError = error;
    }
    await new Promise((resolve) => window.setTimeout(resolve, 1500));
  }

  if (lastError instanceof ApiError) {
    throw lastError;
  }
  throw new Error('Console did not become ready within 60s.');
}

export async function openLaunchedConsole(
  launcher: ConsoleLauncher,
  environmentName: string,
  options: {
    timeoutMs?: number;
    timeoutMessage?: string;
    statusKey?: string;
    onStatus?: (status: LaunchStatus) => void;
  } = {},
): Promise<OpenLaunchedConsoleResult> {
  const tab = openLoadingTab(environmentName);

  try {
    const launchMessage = 'Requesting console launch...';
    options.onStatus?.({
      key: options.statusKey || environmentName,
      message: launchMessage,
    });
    setTabStatus(tab, launchMessage);
    const result = await launchConsoleWithTimeout(
      launcher,
      environmentName,
      options.timeoutMs,
      options.timeoutMessage,
    );
    if (!result.url) {
      throw new Error('Console launch did not return a URL.');
    }
    const consoleUrl = resolveConsoleURL(result.url);

    await waitForConsoleURLReady(consoleUrl);
    const openingMessage = 'Opening admin UI...';
    options.onStatus?.({
      key: options.statusKey || environmentName,
      message: openingMessage,
    });
    setTabStatus(tab, openingMessage);
    if (tab && !tab.closed) {
      tab.location.href = consoleUrl;
      return { url: consoleUrl, openedInTab: true };
    }
    return { url: consoleUrl, openedInTab: false };
  } catch (error) {
    setTabError(tab, error instanceof Error ? error.message : 'Launch failed.');
    throw error;
  }
}
