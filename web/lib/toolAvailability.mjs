export const routeServicesForTool = (proxyRoutes, environmentName, tool) => {
  if (!proxyRoutes || !environmentName || !tool) {
    return [];
  }

  const environmentRoutes = proxyRoutes[environmentName] || {};
  const services = environmentRoutes[tool];
  return Array.isArray(services) ? services : [];
};

export const hasDiscoveredToolRoute = (proxyRoutes, environmentName, tool) =>
  routeServicesForTool(proxyRoutes, environmentName, tool).length > 0;

export const canLaunchRouteBackedTool = ({
  canRead,
  proxyRoutes,
  environmentName,
  tool,
}) => Boolean(canRead) && hasDiscoveredToolRoute(proxyRoutes, environmentName, tool);

export const toolRouteEmptyMessage = ({ allowedByRbac, routeDiscovered }) => {
  if (allowedByRbac && !routeDiscovered) {
    return 'This tool is allowed by your role, but no service route was discovered in this environment.';
  }
  if (!routeDiscovered) {
    return 'No route-backed admin tools were discovered for this environment.';
  }
  return '';
};
