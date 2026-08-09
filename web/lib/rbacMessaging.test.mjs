import assert from 'node:assert/strict';
import test from 'node:test';

import {
  ownershipLabels,
  rbacEmptyStateMessage,
  rbacTroubleshootingExamples,
  shouldShowAdminRBACTroubleshooting,
} from './rbacMessaging.mjs';

test('keeps existing message when environments exist but user has no access', () => {
  const state = rbacEmptyStateMessage(3, 0);

  assert.equal(state.title, 'No environments visible for your account');
  assert.match(state.message, /RBAC does not grant this account access/);
});

test('uses discovery message when no environments exist', () => {
  const state = rbacEmptyStateMessage(0, 0);

  assert.equal(state.title, 'No environments discovered');
});

test('admin troubleshooting is conditional and debug gated', () => {
  assert.equal(shouldShowAdminRBACTroubleshooting({ role: 'admin' }, true), true);
  assert.equal(shouldShowAdminRBACTroubleshooting({ role: 'admin' }, false), false);
  assert.equal(shouldShowAdminRBACTroubleshooting({ role: 'developer' }, true), false);
});

test('troubleshooting examples include role teams and ownership labels', () => {
  const examples = rbacTroubleshootingExamples({ role: 'admin', teams: ['payments', 'risk'] });

  assert.ok(ownershipLabels.includes('envpilot.io/team'));
  assert.ok(ownershipLabels.includes('envpilot.io/owner'));
  assert.ok(examples.some((item) => item.includes('Current role: admin')));
  assert.ok(examples.some((item) => item.includes('payments, risk')));
  assert.ok(examples.some((item) => item.includes('envpilot.io/team or envpilot.io/owner')));
});
