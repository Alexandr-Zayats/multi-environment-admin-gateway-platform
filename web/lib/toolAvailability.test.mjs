import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  canLaunchRouteBackedTool,
  hasDiscoveredToolRoute,
  toolRouteEmptyMessage,
} from './toolAvailability.mjs';

const routes = {
  'dev-cms': {
    mysql: [{ name: 'phpmyadmin' }],
    rabbitmq: [{ name: 'rabbitmq' }],
  },
};

describe('route-backed tool availability', () => {
  it('enables launch only when RBAC allows and a route exists', () => {
    assert.equal(
      canLaunchRouteBackedTool({
        canRead: true,
        proxyRoutes: routes,
        environmentName: 'dev-cms',
        tool: 'mysql',
      }),
      true,
    );
    assert.equal(
      canLaunchRouteBackedTool({
        canRead: true,
        proxyRoutes: routes,
        environmentName: 'dev-cms',
        tool: 'mongodb',
      }),
      false,
    );
    assert.equal(
      canLaunchRouteBackedTool({
        canRead: false,
        proxyRoutes: routes,
        environmentName: 'dev-cms',
        tool: 'mysql',
      }),
      false,
    );
  });

  it('checks routes in the selected environment only', () => {
    assert.equal(hasDiscoveredToolRoute(routes, 'dev-cms', 'mysql'), true);
    assert.equal(hasDiscoveredToolRoute(routes, 'other-cms', 'mysql'), false);
  });

  it('returns specific missing-route messages', () => {
    assert.equal(
      toolRouteEmptyMessage({ allowedByRbac: true, routeDiscovered: false }),
      'This tool is allowed by your role, but no service route was discovered in this environment.',
    );
    assert.equal(
      toolRouteEmptyMessage({ allowedByRbac: false, routeDiscovered: false }),
      'No route-backed admin tools were discovered for this environment.',
    );
    assert.equal(toolRouteEmptyMessage({ allowedByRbac: true, routeDiscovered: true }), '');
  });
});
