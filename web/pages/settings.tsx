import { PlatformShell } from '../components/PlatformShell';
import { ProtectedRoute } from '../components/ProtectedRoute';
import { Badge, Card, CardBody, CardDescription, CardHeader, CardTitle } from '../components/ui';
import { useAuth } from '../lib/auth';
import { useDiscoveryDiagnostics, useOperationalStatus } from '../lib/environmentHooks';
import { providerLabel } from '../components/PlatformShell';

export default function SettingsPage() {
  const { authDisabled, isAdmin, permissions, status, user } = useAuth();
  const operationalStatusQuery = useOperationalStatus();
  const diagnosticsQuery = useDiscoveryDiagnostics();
  const authProvider = operationalStatusQuery.data?.auth;

  return (
    <ProtectedRoute>
      <PlatformShell
        title="Settings"
        description="Current session, RBAC mapping, and platform configuration summary."
      >
        <div className="grid gap-4 lg:grid-cols-2">
          <Card>
            <CardHeader>
              <CardTitle>Current Session</CardTitle>
              <CardDescription>
                Identity and authentication status for this browser session.
              </CardDescription>
            </CardHeader>
            <CardBody className="space-y-4">
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">User</p>
                <p className="mt-1 text-sm font-medium text-slate-100">
                  {user?.name || 'Unknown user'}
                </p>
                <p className="text-sm text-slate-400">{user?.email || 'No email available'}</p>
              </div>
              <div className="flex flex-wrap gap-2">
                <Badge tone={status === 'authenticated' ? 'success' : 'warning'}>{status}</Badge>
                {authDisabled ? <Badge tone="warning">Authentication disabled</Badge> : null}
                {isAdmin ? <Badge tone="brand">Admin</Badge> : null}
                {user?.provider?.display ? (
                  <Badge tone="neutral">{user.provider.display}</Badge>
                ) : null}
              </div>
            </CardBody>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>RBAC Diagnostics</CardTitle>
              <CardDescription>
                Resolved access data returned by the backend for this account.
              </CardDescription>
            </CardHeader>
            <CardBody className="space-y-4">
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">
                  Ownership label
                </p>
                <p className="mt-1 text-sm font-medium text-slate-100">
                  {permissions?.ownershipLabelKey || 'envpilot.io/team'}
                </p>
              </div>
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Teams</p>
                <div className="mt-2 flex flex-wrap gap-2">
                  {(permissions?.teams || []).length > 0 ? (
                    permissions?.teams.map((team) => (
                      <Badge key={team} tone="neutral">
                        {team}
                      </Badge>
                    ))
                  ) : (
                    <span className="text-sm text-slate-500">No teams resolved</span>
                  )}
                </div>
              </div>
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Roles</p>
                <div className="mt-2 flex flex-wrap gap-2">
                  {(permissions?.roles || ([permissions?.role].filter(Boolean) as string[])).map(
                    (role) => (
                      <Badge key={role} tone="brand">
                        {role}
                      </Badge>
                    ),
                  )}
                </div>
              </div>
            </CardBody>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>Platform Configuration</CardTitle>
              <CardDescription>Runtime status reported by the gateway backend.</CardDescription>
            </CardHeader>
            <CardBody className="grid gap-4 sm:grid-cols-2">
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">
                  Configured provider
                </p>
                <p className="mt-1 truncate text-sm font-medium text-slate-100">
                  {providerLabel(authProvider?.provider) || 'unknown'}
                </p>
                <p className="mt-0.5 text-xs text-slate-500">
                  Backend default — your session may use a different provider
                </p>
              </div>
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Auth status</p>
                <p className="mt-1 text-sm font-medium text-slate-100">
                  {authProvider?.status || 'unknown'}
                </p>
              </div>
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">Kubernetes</p>
                <p className="mt-1 text-sm font-medium text-slate-100">
                  {operationalStatusQuery.data?.kubernetes.status || 'unknown'}
                </p>
              </div>
              <div>
                <p className="text-xs uppercase tracking-[0.16em] text-slate-500">
                  Discovery updated
                </p>
                <p className="mt-1 text-sm font-medium text-slate-100">
                  {diagnosticsQuery.data?.updatedAt || 'unknown'}
                </p>
              </div>
            </CardBody>
          </Card>
        </div>
      </PlatformShell>
    </ProtectedRoute>
  );
}
