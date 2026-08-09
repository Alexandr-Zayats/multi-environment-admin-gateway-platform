import assert from 'node:assert/strict';
import test from 'node:test';

import { isAbortError, routeGuardRedirectTarget } from './abort.mjs';

test('isAbortError detects DOMException aborts', () => {
  const error = new DOMException('The operation was aborted.', 'AbortError');

  assert.equal(isAbortError(error), true);
});

test('route guard does not redirect on AbortError', () => {
  const error = new DOMException('The operation was aborted.', 'AbortError');

  assert.equal(routeGuardRedirectTarget(error, '/metrics'), null);
});

test('route guard preserves fallback for non-abort errors', () => {
  assert.equal(
    routeGuardRedirectTarget(new Error('diagnostics unavailable'), '/metrics'),
    '/metrics',
  );
});
