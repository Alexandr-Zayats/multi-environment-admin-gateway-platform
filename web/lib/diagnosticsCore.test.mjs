import assert from 'node:assert/strict';
import test from 'node:test';

import { diagnosticsFailureMessage, getInformerStatus } from './diagnosticsCore.mjs';

test('diagnosticsFailureMessage includes HTTP status and body', () => {
  assert.equal(
    diagnosticsFailureMessage({ status: 404, body: '{"error":"not found"}' }),
    'Diagnostics endpoint returned HTTP 404: {"error":"not found"}',
  );
});

test('diagnosticsFailureMessage includes HTTP status without body', () => {
  assert.equal(
    diagnosticsFailureMessage({ status: 500, body: '' }),
    'Diagnostics endpoint returned HTTP 500.',
  );
});

test('diagnosticsFailureMessage handles network failures', () => {
  assert.equal(
    diagnosticsFailureMessage(new Error('Failed to fetch')),
    'Diagnostics request failed: Failed to fetch',
  );
});

test('getInformerStatus uses signal age instead of synced flag alone', () => {
  assert.equal(getInformerStatus({ synced: true, status: 'ok', signalAgeSeconds: 30 }), 'ok');
  assert.equal(getInformerStatus({ synced: true, status: 'ok', signalAgeSeconds: 601 }), 'warning');
  assert.equal(getInformerStatus({ synced: true, status: 'ok', signalAgeSeconds: 1801 }), 'error');
});

test('getInformerStatus treats unsynced and stale statuses consistently', () => {
  assert.equal(getInformerStatus({ synced: false, status: 'ok', signalAgeSeconds: 0 }), 'error');
  assert.equal(
    getInformerStatus({ synced: true, status: 'stale', signalAgeSeconds: 120 }),
    'warning',
  );
  assert.equal(
    getInformerStatus({ synced: true, status: 'expired', signalAgeSeconds: 120 }),
    'error',
  );
});
