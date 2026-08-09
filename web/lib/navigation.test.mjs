import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { activeNavigationSection, isNavigationItemActive, normalizePath } from './navigation.mjs';

describe('navigation active state', () => {
  it('normalizes query strings, hashes, and trailing slashes', () => {
    assert.equal(normalizePath('/metrics/?tab=proxy#top'), '/metrics');
    assert.equal(normalizePath('/'), '/');
  });

  it('matches exact top-level routes', () => {
    assert.equal(isNavigationItemActive('/environments', '/environments'), true);
    assert.equal(isNavigationItemActive('/admin-uis', '/admin-uis'), true);
    assert.equal(isNavigationItemActive('/databases', '/databases'), true);
    assert.equal(isNavigationItemActive('/queues', '/queues'), true);
    assert.equal(isNavigationItemActive('/metrics', '/metrics'), true);
    assert.equal(isNavigationItemActive('/settings', '/settings'), true);
  });

  it('supports safe nested route matching', () => {
    assert.equal(isNavigationItemActive('/admin-uis/kan-1733', '/admin-uis'), true);
    assert.equal(isNavigationItemActive('/metrics/proxy', '/metrics'), true);
    assert.equal(isNavigationItemActive('/metrics-old', '/metrics'), false);
    assert.equal(isNavigationItemActive('/admin-uis-old', '/admin-uis'), false);
  });

  it('keeps environment detail routes under Environments', () => {
    assert.equal(activeNavigationSection('/'), 'environments');
    assert.equal(activeNavigationSection('/environments'), 'environments');
    assert.equal(activeNavigationSection('/environments/kan-1733'), 'environments');
    assert.equal(activeNavigationSection('/env/kan-1733'), 'environments');
  });

  it('does not hardcode the first item as active', () => {
    assert.equal(activeNavigationSection('/metrics'), 'metrics');
    assert.equal(activeNavigationSection('/admin-uis'), 'admin-ui');
    assert.equal(activeNavigationSection('/unknown'), null);
  });
});
