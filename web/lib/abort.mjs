export function isAbortError(error) {
  return Boolean(
    error &&
      typeof error === 'object' &&
      'name' in error &&
      error.name === 'AbortError',
  );
}

export function routeGuardRedirectTarget(error, fallbackTarget) {
  if (isAbortError(error)) {
    return null;
  }

  return fallbackTarget || null;
}
