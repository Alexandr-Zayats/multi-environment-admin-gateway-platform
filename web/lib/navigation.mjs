export const platformNavigation = [
  { label: 'Environments', href: '/environments', section: 'environments' },
  { label: 'Admin UIs', href: '/admin-uis', section: 'admin-ui' },
  { label: 'Databases', href: '/databases', section: 'databases' },
  { label: 'Queues', href: '/queues', section: 'queues' },
  { label: 'Metrics', href: '/metrics', section: 'metrics' },
  { label: 'Settings', href: '/settings', section: 'settings' },
];

export function normalizePath(input) {
  const [pathWithQuery = '/'] = String(input || '/').split('#');
  const [path = '/'] = pathWithQuery.split('?');
  const normalized = path || '/';

  if (normalized.length > 1) {
    return normalized.replace(/\/+$/, '');
  }

  return normalized;
}

function isNestedRoute(pathname, href) {
  return pathname.startsWith(`${href}/`);
}

export function isNavigationItemActive(pathname, href) {
  const currentPath = normalizePath(pathname);
  const itemHref = normalizePath(href);

  if (currentPath === itemHref) {
    return true;
  }

  if (itemHref === '/environments') {
    return (
      currentPath === '/' ||
      currentPath === '/env' ||
      isNestedRoute(currentPath, '/env') ||
      isNestedRoute(currentPath, itemHref)
    );
  }

  return isNestedRoute(currentPath, itemHref);
}

export function activeNavigationSection(pathname, items = platformNavigation) {
  const match = items.find((item) => isNavigationItemActive(pathname, item.href));
  return match?.section || null;
}
