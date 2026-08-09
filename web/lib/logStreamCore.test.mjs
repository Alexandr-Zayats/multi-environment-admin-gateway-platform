import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  buildLogStreamWebSocketURL,
  hasExhaustedReconnects,
  logStreamStatusMessage,
  reconnectDelayForAttempt,
  shouldReconnectLogStream,
  websocketProtocolForPage,
} from './logStreamCore.mjs';

describe('log stream websocket core', () => {
  it('uses wss for https pages and ws for local http pages', () => {
    assert.equal(websocketProtocolForPage('https:'), 'wss:');
    assert.equal(websocketProtocolForPage('http:'), 'ws:');
  });

  it('builds websocket URLs from the browser host when no apiBase is set', () => {
    assert.equal(
      buildLogStreamWebSocketURL({
        pageProtocol: 'https:',
        pageHost: 'admin-gateway.dev.example.com',
        environment: 'dev-cms',
        pod: 'api-123',
        container: 'php',
        tail: 100,
      }),
      'wss://admin-gateway.dev.example.com/environments/dev-cms/logs/stream?pod=api-123&container=php&tail=100&follow=true',
    );
  });

  it('prepends relative apiBase so the WS request reaches the Go backend', () => {
    assert.equal(
      buildLogStreamWebSocketURL({
        apiBase: '/api',
        pageProtocol: 'https:',
        pageHost: 'admin-gateway.dev.example.com',
        environment: 'dev-cms',
        pod: 'api-123',
        container: 'php',
        tail: 100,
      }),
      'wss://admin-gateway.dev.example.com/api/environments/dev-cms/logs/stream?pod=api-123&container=php&tail=100&follow=true',
    );
  });

  it('keeps absolute API base support for split deployments', () => {
    assert.equal(
      buildLogStreamWebSocketURL({
        apiBase: 'https://gateway.internal/base',
        environment: 'dev-cms',
        pod: 'api-123',
        container: 'php',
        tail: 100,
      }),
      'wss://gateway.internal/base/environments/dev-cms/logs/stream?pod=api-123&container=php&tail=100&follow=true',
    );
  });

  it('falls back to same-origin /api for browser-unsafe cluster-internal API bases', () => {
    assert.equal(
      buildLogStreamWebSocketURL({
        apiBase: 'http://admin-gateway-admin-gateway:8080',
        pageProtocol: 'https:',
        pageHost: 'admin-gateway.dev.example.com',
        environment: 'dev-cms',
        pod: 'api-123',
        container: 'php',
        tail: 100,
      }),
      'wss://admin-gateway.dev.example.com/api/environments/dev-cms/logs/stream?pod=api-123&container=php&tail=100&follow=true',
    );
  });

  it('does not reconnect for intentional close or permanent statuses', () => {
    assert.equal(
      shouldReconnectLogStream({ intentionalClose: true, status: 0, code: 1006 }),
      false,
    );
    assert.equal(
      shouldReconnectLogStream({ intentionalClose: false, status: 401, code: 1006 }),
      false,
    );
    assert.equal(
      shouldReconnectLogStream({ intentionalClose: false, status: 403, code: 1006 }),
      false,
    );
    assert.equal(
      shouldReconnectLogStream({ intentionalClose: false, status: 404, code: 1006 }),
      false,
    );
  });

  it('reconnects transient closes with backoff', () => {
    assert.equal(
      shouldReconnectLogStream({ intentionalClose: false, status: 0, code: 1006 }),
      true,
    );
    assert.equal(reconnectDelayForAttempt(0), 1000);
    assert.equal(reconnectDelayForAttempt(1), 2000);
    assert.equal(reconnectDelayForAttempt(2), 5000);
    assert.equal(reconnectDelayForAttempt(3), 10000);
    assert.equal(reconnectDelayForAttempt(4), 30000);
    assert.equal(reconnectDelayForAttempt(99), 30000);
  });

  it('limits reconnect attempts', () => {
    assert.equal(hasExhaustedReconnects(0), false);
    assert.equal(hasExhaustedReconnects(4), false);
    assert.equal(hasExhaustedReconnects(5), true);
    assert.equal(hasExhaustedReconnects(100), true);
  });

  it('returns useful permanent failure messages', () => {
    assert.match(logStreamStatusMessage(401), /authentication failed/);
    assert.match(logStreamStatusMessage(403), /permission/);
    assert.match(logStreamStatusMessage(404), /not found/);
  });
});
