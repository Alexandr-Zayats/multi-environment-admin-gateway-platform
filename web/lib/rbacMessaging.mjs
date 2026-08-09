export const ownershipLabels = ['envpilot.io/team', 'envpilot.io/owner'];

export function shouldShowAdminRBACTroubleshooting(permissions, debugEnabled = false) {
  return Boolean(debugEnabled && permissions?.role === 'admin');
}

export function rbacEmptyStateMessage(totalEnvironments, visibleEnvironments) {
  if (totalEnvironments > 0 && visibleEnvironments === 0) {
    return {
      title: 'No environments visible for your account',
      message:
        'Environments exist, but RBAC does not grant this account access to any of them. Ask an administrator to review your team mapping.',
      guidance:
        'Environment visibility is based on namespace ownership labels and your assigned teams. This is not a discovery failure.',
    };
  }

  return {
    title: 'No environments discovered',
    message: 'No Kubernetes namespaces currently match the Environment Portal discovery labels.',
    guidance: 'Add the required environment label to a namespace and refresh discovery.',
  };
}

export function rbacTroubleshootingExamples(permissions) {
  const teams =
    Array.isArray(permissions?.teams) && permissions.teams.length > 0
      ? permissions.teams.join(', ')
      : 'none';
  const role = permissions?.role || 'unknown';

  return [
    `Current role: ${role}`,
    `Current teams: ${teams}`,
    `Ownership labels: ${ownershipLabels.join(' or ')}`,
    'Mismatch examples: namespace has envpilot.io/team=payments but user teams do not include payments.',
    'Mismatch examples: namespace has no ownership label while RBAC filtering is enabled.',
  ];
}
