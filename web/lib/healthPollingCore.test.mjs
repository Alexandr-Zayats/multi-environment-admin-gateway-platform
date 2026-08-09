import assert from 'node:assert/strict';
import test from 'node:test';

import {
  deriveOperationalHealthState,
  resolveHealthPollingInterval,
} from './healthPollingCore.mjs';

test('resolveHealthPollingInterval uses configured interval with a lower bound', () => {
  assert.equal(resolveHealthPollingInterval('15000'), 15000);
  assert.equal(resolveHealthPollingInterval('1000'), 5000);
});

test('resolveHealthPollingInterval falls back for invalid values', () => {
  assert.equal(resolveHealthPollingInterval('not-a-number', 60000), 60000);
  assert.equal(resolveHealthPollingInterval('', 60000), 60000);
});

test('deriveOperationalHealthState returns healthy degraded failed states', () => {
  assert.equal(deriveOperationalHealthState(undefined, null), 'degraded');
  assert.equal(
    deriveOperationalHealthState({ kubernetes: { enabled: false, available: false } }, null),
    'healthy',
  );
  assert.equal(
    deriveOperationalHealthState({ kubernetes: { enabled: true, available: true } }, null),
    'healthy',
  );
  assert.equal(
    deriveOperationalHealthState({ kubernetes: { enabled: true, available: false } }, null),
    'degraded',
  );
  assert.equal(
    deriveOperationalHealthState(
      { kubernetes: { enabled: true, available: true } },
      new Error('failed'),
    ),
    'failed',
  );
});
