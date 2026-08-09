import { createHash } from 'crypto';
import http, { type IncomingMessage, type ServerResponse } from 'http';
import { AddressInfo, type Socket } from 'net';
import { expect, test } from '@playwright/test';

let server: http.Server;
let baseURL: string;
const sockets = new Set<Socket>();
let requestedPaths: string[] = [];

test.beforeAll(async () => {
  server = createMockGateway();
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const address = server.address() as AddressInfo;
  baseURL = `http://127.0.0.1:${address.port}`;
});

test.afterAll(async () => {
  for (const socket of sockets) {
    socket.destroy();
  }
  await new Promise<void>((resolve, reject) => {
    server.close((error) => (error ? reject(error) : resolve()));
  });
});

test.beforeEach(() => {
  requestedPaths = [];
});

test('application admin UI renders behind path prefix with rewritten static assets', async ({
  page,
}) => {
  await page.goto(`${baseURL}/admin-ui/kan-1733/`);

  await expect(page.getByRole('heading', { name: 'Application Admin' })).toBeVisible();
  await expect(page.getByTestId('asset-status')).toHaveText('assets-loaded');
  await expect(page.locator('body')).toHaveCSS('background-color', 'rgb(240, 247, 255)');
  await expect(page.getByTestId('route-prefix')).toHaveText('/admin-ui/kan-1733/');
});

test('application admin UI preserves login session under path prefix', async ({
  page,
  context,
}) => {
  await page.goto(`${baseURL}/admin-ui/kan-1733/login`);
  await page.getByLabel('Username').fill('developer');
  await page.getByLabel('Password').fill('secret');
  await page.getByRole('button', { name: 'Sign in' }).click();

  await expect(page).toHaveURL(`${baseURL}/admin-ui/kan-1733/dashboard`);
  await expect(page.getByRole('heading', { name: 'Session Active' })).toBeVisible();

  await page.reload();
  await expect(page.getByTestId('session-user')).toHaveText('developer');

  const cookies = await context.cookies(`${baseURL}/admin-ui/kan-1733/dashboard`);
  const sessionCookie = cookies.find((cookie) => cookie.name === 'app_admin_session');
  expect(sessionCookie).toBeTruthy();
  expect(sessionCookie?.path).toBe('/admin-ui/kan-1733');
});

test('application admin UI websocket works through path prefix', async ({ page }) => {
  await page.goto(`${baseURL}/admin-ui/kan-1733/`);

  await expect(page.getByTestId('websocket-status')).toHaveText('connected:admin-ui-kan-1733');
});

test('RabbitMQ UI renders, persists session, and receives websocket events', async ({
  page,
  context,
}) => {
  await page.goto(`${baseURL}/rabbitmq/kan-1733/`);

  await expect(page.getByRole('heading', { name: 'RabbitMQ Management' })).toBeVisible();
  await expect(page.getByTestId('asset-status')).toHaveText('rabbit-assets-loaded');
  await expect(page.getByTestId('websocket-status')).toHaveText('connected:rabbitmq-kan-1733');

  await page.getByLabel('RabbitMQ user').fill('developer');
  await page.getByLabel('RabbitMQ password').fill('secret');
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByTestId('session-user')).toHaveText('developer');

  await page.reload();
  await expect(page.getByTestId('session-user')).toHaveText('developer');

  const cookies = await context.cookies(`${baseURL}/rabbitmq/kan-1733/`);
  const sessionCookie = cookies.find((cookie) => cookie.name === 'rabbitmq_session');
  expect(sessionCookie).toBeTruthy();
  expect(sessionCookie?.path).toBe('/rabbitmq/kan-1733');
  expectNoBarePathRequests([
    '/assets/rabbit.css',
    '/assets/rabbit.js',
    '/login',
    '/session',
    '/ws',
  ]);
});

test('phpMyAdmin renders and keeps session under proxied mysql prefix', async ({
  page,
  context,
}) => {
  await page.goto(`${baseURL}/api/proxy/kan-1733/mysql/index.php`);

  await expect(page.getByRole('heading', { name: 'phpMyAdmin' })).toBeVisible();
  await expect(page.getByTestId('asset-status')).toHaveText('phpmyadmin-assets-loaded');

  await page.getByLabel('Username').fill('cms');
  await page.getByLabel('Password').fill('secret');
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByTestId('session-user')).toHaveText('cms');

  await page.reload();
  await expect(page.getByTestId('session-user')).toHaveText('cms');

  const cookies = await context.cookies(`${baseURL}/api/proxy/kan-1733/mysql/index.php`);
  const sessionCookie = cookies.find((cookie) => cookie.name === 'phpmyadmin_session');
  expect(sessionCookie).toBeTruthy();
  expect(sessionCookie?.path).toBe('/api/proxy/kan-1733/mysql');
  expectNoBarePathRequests([
    '/index.php',
    '/themes/pma.css',
    '/js/pma.js',
    '/login.php',
    '/session.php',
  ]);
});

test('mongo-express route keeps assets and forms under proxied mongodb prefix', async ({
  page,
  context,
}) => {
  await page.goto(`${baseURL}/proxy/mongodb/kan-1733/`);

  await expect(page.getByRole('heading', { name: 'Mongo Express' })).toBeVisible();
  await expect(page.getByTestId('asset-status')).toHaveText('mongo-assets-loaded');

  await page.getByLabel('Mongo user').fill('developer');
  await page.getByLabel('Mongo password').fill('secret');
  await page.getByRole('button', { name: 'Log in' }).click();
  await expect(page.getByTestId('session-user')).toHaveText('developer');

  await page.reload();
  await expect(page.getByTestId('session-user')).toHaveText('developer');

  const cookies = await context.cookies(`${baseURL}/proxy/mongodb/kan-1733/`);
  const sessionCookie = cookies.find((cookie) => cookie.name === 'mongo_express_session');
  expect(sessionCookie).toBeTruthy();
  expect(sessionCookie?.path).toBe('/proxy/mongodb/kan-1733');
  expectNoBarePathRequests(['/assets/mongo.css', '/static/mongo.js', '/login', '/session']);
});

function createMockGateway() {
  const appSessions = new Map<string, string>();
  const rabbitSessions = new Map<string, string>();
  const phpMyAdminSessions = new Map<string, string>();

  const mock = http.createServer((request, response) => {
    const requestURL = new URL(request.url || '/', 'http://127.0.0.1');
    const path = requestURL.pathname;
    requestedPaths.push(path);

    if (path === '/admin-ui/kan-1733/' || path === '/admin-ui/kan-1733') {
      return writeHTML(response, adminUIHTML('/admin-ui/kan-1733'));
    }
    if (path === '/admin-ui/kan-1733/login') {
      if (request.method === 'POST') {
        return readForm(request, (form) => {
          const token = deterministicToken('app', form.get('username') || 'developer');
          appSessions.set(token, form.get('username') || 'developer');
          response.writeHead(303, {
            Location: '/admin-ui/kan-1733/dashboard',
            'Set-Cookie': `app_admin_session=${token}; Path=/admin-ui/kan-1733; HttpOnly; SameSite=Lax`,
          });
          response.end();
        });
      }
      return writeHTML(response, loginHTML('/admin-ui/kan-1733/login', 'Username', 'Password'));
    }
    if (path === '/admin-ui/kan-1733/dashboard') {
      const user = sessionUser(request, 'app_admin_session', appSessions);
      if (!user) {
        response.writeHead(302, { Location: '/admin-ui/kan-1733/login' });
        response.end();
        return;
      }
      return writeHTML(response, dashboardHTML('Session Active', user));
    }
    if (path === '/admin-ui/kan-1733/assets/app.css') {
      return writeCSS(response, 'body { background-color: rgb(240, 247, 255); }');
    }
    if (path === '/admin-ui/kan-1733/static/app.js') {
      return writeJS(
        response,
        `window.assetStatus = 'assets-loaded'; document.querySelector('[data-testid="asset-status"]').textContent = window.assetStatus; connectWS('/admin-ui/kan-1733/ws');`,
      );
    }

    if (path === '/rabbitmq/kan-1733/' || path === '/rabbitmq/kan-1733') {
      return writeHTML(response, rabbitMQHTML('/rabbitmq/kan-1733'));
    }
    if (path === '/rabbitmq/kan-1733/login' && request.method === 'POST') {
      return readForm(request, (form) => {
        const token = deterministicToken('rabbitmq', form.get('username') || 'developer');
        rabbitSessions.set(token, form.get('username') || 'developer');
        response.writeHead(303, {
          Location: '/rabbitmq/kan-1733/',
          'Set-Cookie': `rabbitmq_session=${token}; Path=/rabbitmq/kan-1733; HttpOnly; SameSite=Lax`,
        });
        response.end();
      });
    }
    if (path === '/rabbitmq/kan-1733/session') {
      return writeJSON(response, {
        user: sessionUser(request, 'rabbitmq_session', rabbitSessions) || '',
      });
    }
    if (path === '/rabbitmq/kan-1733/assets/rabbit.css') {
      return writeCSS(response, '#rabbit-shell { border-left: 4px solid rgb(255, 102, 0); }');
    }
    if (path === '/rabbitmq/kan-1733/assets/rabbit.js') {
      return writeJS(
        response,
        `window.assetStatus = 'rabbit-assets-loaded'; document.querySelector('[data-testid="asset-status"]').textContent = window.assetStatus; loadSession('/rabbitmq/kan-1733/session'); connectWS('/rabbitmq/kan-1733/ws');`,
      );
    }

    if (path === '/proxy/mongodb/kan-1733/' || path === '/proxy/mongodb/kan-1733') {
      return writeHTML(response, mongoExpressHTML('/proxy/mongodb/kan-1733'));
    }
    if (path === '/proxy/mongodb/kan-1733/login' && request.method === 'POST') {
      return readForm(request, (form) => {
        const token = deterministicToken('mongo-express', form.get('username') || 'developer');
        appSessions.set(token, form.get('username') || 'developer');
        response.writeHead(303, {
          Location: '/proxy/mongodb/kan-1733/',
          'Set-Cookie': `mongo_express_session=${token}; Path=/proxy/mongodb/kan-1733; HttpOnly; SameSite=Lax`,
        });
        response.end();
      });
    }
    if (path === '/proxy/mongodb/kan-1733/session') {
      return writeJSON(response, {
        user: sessionUser(request, 'mongo_express_session', appSessions) || '',
      });
    }
    if (path === '/proxy/mongodb/kan-1733/assets/mongo.css') {
      return writeCSS(response, '#mongo-shell { border-left: 4px solid rgb(19, 170, 82); }');
    }
    if (path === '/proxy/mongodb/kan-1733/static/mongo.js') {
      return writeJS(
        response,
        `window.assetStatus = 'mongo-assets-loaded'; document.querySelector('[data-testid="asset-status"]').textContent = window.assetStatus; loadSession('/proxy/mongodb/kan-1733/session');`,
      );
    }

    if (path === '/api/proxy/kan-1733/mysql/index.php') {
      return writeHTML(response, phpMyAdminHTML('/api/proxy/kan-1733/mysql'));
    }
    if (path === '/api/proxy/kan-1733/mysql/login.php' && request.method === 'POST') {
      return readForm(request, (form) => {
        const token = deterministicToken('phpmyadmin', form.get('username') || 'cms');
        phpMyAdminSessions.set(token, form.get('username') || 'cms');
        response.writeHead(303, {
          Location: '/api/proxy/kan-1733/mysql/index.php',
          'Set-Cookie': `phpmyadmin_session=${token}; Path=/api/proxy/kan-1733/mysql; HttpOnly; SameSite=Lax`,
        });
        response.end();
      });
    }
    if (path === '/api/proxy/kan-1733/mysql/session.php') {
      return writeJSON(response, {
        user: sessionUser(request, 'phpmyadmin_session', phpMyAdminSessions) || '',
      });
    }
    if (path === '/api/proxy/kan-1733/mysql/themes/pma.css') {
      return writeCSS(response, '#phpmyadmin-shell { border-left: 4px solid rgb(66, 133, 244); }');
    }
    if (path === '/api/proxy/kan-1733/mysql/js/pma.js') {
      return writeJS(
        response,
        `window.assetStatus = 'phpmyadmin-assets-loaded'; document.querySelector('[data-testid="asset-status"]').textContent = window.assetStatus; loadSession('/api/proxy/kan-1733/mysql/session.php');`,
      );
    }

    response.writeHead(404, { 'Content-Type': 'text/plain' });
    response.end(`not found: ${path}`);
  });

  mock.on('connection', (socket) => {
    sockets.add(socket);
    socket.on('close', () => sockets.delete(socket));
  });

  mock.on('upgrade', (request, socket) => {
    const requestURL = new URL(request.url || '/', 'http://127.0.0.1');
    requestedPaths.push(requestURL.pathname);
    const messageByPath: Record<string, string> = {
      '/admin-ui/kan-1733/ws': 'connected:admin-ui-kan-1733',
      '/rabbitmq/kan-1733/ws': 'connected:rabbitmq-kan-1733',
    };
    const message = messageByPath[requestURL.pathname];
    if (!message) {
      socket.destroy();
      return;
    }

    const key = request.headers['sec-websocket-key'];
    if (typeof key !== 'string') {
      socket.destroy();
      return;
    }
    const accept = createHash('sha1')
      .update(`${key}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`)
      .digest('base64');

    socket.write(
      [
        'HTTP/1.1 101 Switching Protocols',
        'Upgrade: websocket',
        'Connection: Upgrade',
        `Sec-WebSocket-Accept: ${accept}`,
        '',
        '',
      ].join('\r\n'),
    );
    socket.write(websocketTextFrame(message));
    setTimeout(() => socket.end(), 50);
  });

  return mock;
}

function adminUIHTML(prefix: string) {
  return pageShell(
    'Application Admin',
    `<base href="${prefix}/"><link rel="stylesheet" href="${prefix}/assets/app.css"><script defer src="${prefix}/static/app.js"></script>`,
    `<main><h1>Application Admin</h1><p data-testid="route-prefix">${prefix}/</p><p data-testid="asset-status">loading</p><p data-testid="websocket-status">connecting</p><a href="${prefix}/login">Login</a></main>`,
  );
}

function rabbitMQHTML(prefix: string) {
  return pageShell(
    'RabbitMQ Management',
    `<link rel="stylesheet" href="${prefix}/assets/rabbit.css"><script defer src="${prefix}/assets/rabbit.js"></script>`,
    `<main id="rabbit-shell"><h1>RabbitMQ Management</h1><p data-testid="asset-status">loading</p><p data-testid="websocket-status">connecting</p><p data-testid="session-user"></p><form method="post" action="${prefix}/login"><label>RabbitMQ user<input name="username"></label><label>RabbitMQ password<input name="password" type="password"></label><button>Log in</button></form></main>`,
  );
}

function phpMyAdminHTML(prefix: string) {
  return pageShell(
    'phpMyAdmin',
    `<base href="${prefix}/"><link rel="stylesheet" href="${prefix}/themes/pma.css"><script defer src="${prefix}/js/pma.js"></script>`,
    `<main id="phpmyadmin-shell"><h1>phpMyAdmin</h1><p data-testid="asset-status">loading</p><p data-testid="session-user"></p><form method="post" action="${prefix}/login.php"><label>Username<input name="username"></label><label>Password<input name="password" type="password"></label><button>Log in</button></form></main>`,
  );
}

function mongoExpressHTML(prefix: string) {
  return pageShell(
    'Mongo Express',
    `<link rel="stylesheet" href="${prefix}/assets/mongo.css"><script defer src="${prefix}/static/mongo.js"></script>`,
    `<main id="mongo-shell"><h1>Mongo Express</h1><p data-testid="asset-status">loading</p><p data-testid="session-user"></p><form method="post" action="${prefix}/login"><label>Mongo user<input name="username"></label><label>Mongo password<input name="password" type="password"></label><button>Log in</button></form></main>`,
  );
}

function loginHTML(action: string, usernameLabel: string, passwordLabel: string) {
  return pageShell(
    'Login',
    '',
    `<main><h1>Login</h1><form method="post" action="${action}"><label>${usernameLabel}<input name="username"></label><label>${passwordLabel}<input name="password" type="password"></label><button>Sign in</button></form></main>`,
  );
}

function dashboardHTML(title: string, user: string) {
  return pageShell(
    title,
    '',
    `<main><h1>${title}</h1><p data-testid="session-user">${escapeHTML(user)}</p></main>`,
  );
}

function pageShell(title: string, head: string, body: string) {
  return `<!doctype html><html><head><meta charset="utf-8"><title>${title}</title>${head}<script>${browserHelpers()}</script></head><body>${body}</body></html>`;
}

function browserHelpers() {
  return `
    function connectWS(path) {
      const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:';
      const socket = new WebSocket(protocol + '//' + location.host + path);
      socket.onmessage = function(event) {
        document.querySelector('[data-testid="websocket-status"]').textContent = event.data;
        socket.close();
      };
    }
    async function loadSession(path) {
      const response = await fetch(path, { credentials: 'include' });
      const payload = await response.json();
      document.querySelector('[data-testid="session-user"]').textContent = payload.user || '';
    }
  `;
}

function readForm(request: IncomingMessage, callback: (form: URLSearchParams) => void) {
  const chunks: Buffer[] = [];
  request.on('data', (chunk) => chunks.push(Buffer.from(chunk)));
  request.on('end', () => callback(new URLSearchParams(Buffer.concat(chunks).toString('utf8'))));
}

function writeHTML(response: ServerResponse, html: string) {
  response.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' });
  response.end(html);
}

function writeCSS(response: ServerResponse, css: string) {
  response.writeHead(200, { 'Content-Type': 'text/css; charset=utf-8' });
  response.end(css);
}

function writeJS(response: ServerResponse, js: string) {
  response.writeHead(200, { 'Content-Type': 'application/javascript; charset=utf-8' });
  response.end(js);
}

function writeJSON(response: ServerResponse, payload: unknown) {
  response.writeHead(200, { 'Content-Type': 'application/json; charset=utf-8' });
  response.end(JSON.stringify(payload));
}

function deterministicToken(scope: string, user: string) {
  return createHash('sha256').update(`${scope}:${user}`).digest('hex').slice(0, 16);
}

function sessionUser(request: IncomingMessage, name: string, sessions: Map<string, string>) {
  const cookie = request.headers.cookie || '';
  const token = cookie
    .split(';')
    .map((part) => part.trim())
    .find((part) => part.startsWith(`${name}=`))
    ?.slice(name.length + 1);
  return token ? sessions.get(token) : '';
}

function websocketTextFrame(message: string) {
  const payload = Buffer.from(message);
  if (payload.length >= 126) {
    throw new Error('test websocket payload is too large');
  }
  return Buffer.concat([Buffer.from([0x81, payload.length]), payload]);
}

function escapeHTML(value: string) {
  return value.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;');
}

function expectNoBarePathRequests(paths: string[]) {
  for (const path of paths) {
    expect(
      requestedPaths,
      `did not expect bare request to ${path}; saw ${requestedPaths.join(', ')}`,
    ).not.toContain(path);
  }
}
