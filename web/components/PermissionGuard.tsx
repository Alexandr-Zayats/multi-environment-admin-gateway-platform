import { type ReactNode } from 'react';
import type { EnvironmentToolAction } from '../types/environment';
import type { PermissionAction } from '../types/auth';
import { AccessDenied } from './AccessDenied';
import { useAuth } from '../lib/auth';

type PermissionGuardProps = {
  tool: EnvironmentToolAction;
  action: PermissionAction;
  children: ReactNode;
  fallback?: ReactNode;
};

export function PermissionGuard({ tool, action, children, fallback }: PermissionGuardProps) {
  const { canUseTool, permissionsLoading, isLoading, permissions } = useAuth();

  if (isLoading || permissionsLoading) {
    return <p>Checking permissions…</p>;
  }

  if (permissions && canUseTool(tool, action)) {
    return <>{children}</>;
  }

  if (fallback) {
    return <>{fallback}</>;
  }

  return (
    <AccessDenied
      title="Permission denied"
      message={`You do not have ${action} access for ${tool}.`}
    />
  );
}
