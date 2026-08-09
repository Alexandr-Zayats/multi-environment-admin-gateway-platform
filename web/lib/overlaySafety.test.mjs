import assert from 'node:assert/strict';
import test from 'node:test';

import {
  countPointerEventsTraps,
  isOverlayVisuallyHidden,
  isPointerEventsTrap,
} from './overlaySafety.mjs';

test('isOverlayVisuallyHidden detects hidden overlay snapshots', () => {
  assert.equal(
    isOverlayVisuallyHidden({ opacity: '0', display: 'block', visibility: 'visible' }),
    true,
  );
  assert.equal(
    isOverlayVisuallyHidden({ opacity: '1', display: 'none', visibility: 'visible' }),
    true,
  );
  assert.equal(
    isOverlayVisuallyHidden({ opacity: '1', display: 'block', visibility: 'hidden' }),
    true,
  );
  assert.equal(
    isOverlayVisuallyHidden({ opacity: '1', display: 'block', visibility: 'visible' }),
    false,
  );
});

test('isPointerEventsTrap detects invisible overlays that still receive pointer events', () => {
  assert.equal(
    isPointerEventsTrap({
      opacity: '0',
      display: 'block',
      visibility: 'visible',
      pointerEvents: 'auto',
    }),
    true,
  );
  assert.equal(
    isPointerEventsTrap({
      opacity: '0',
      display: 'block',
      visibility: 'visible',
      pointerEvents: 'none',
    }),
    false,
  );
});

test('countPointerEventsTraps counts only unsafe overlays', () => {
  assert.equal(
    countPointerEventsTraps([
      { opacity: '0', display: 'block', visibility: 'visible', pointerEvents: 'auto' },
      { opacity: '1', display: 'block', visibility: 'visible', pointerEvents: 'auto' },
      { opacity: '0', display: 'block', visibility: 'visible', pointerEvents: 'none' },
    ]),
    1,
  );
});
