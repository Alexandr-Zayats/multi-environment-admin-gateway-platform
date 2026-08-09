export type AuthStatus = 'idle' | 'loading' | 'authenticated' | 'unauthenticated' | 'error';

export type AuthError = string | null;

export type PermissionAction = 'read' | 'launch';

export type ToolPermission = {
  read: boolean;
  launch: boolean;
};

export type AuthPermissions = {
  email: string;
  role: string;
  roles?: string[];
  teams: string[];
  ownershipLabelKey?: string;
  canViewAllEnvironments?: boolean;
  permissions: Record<string, ToolPermission>;
};

export interface AuthUser {
  email: string;
  name: string;
  avatar: string;
  provider?: { name: string; display: string };
}

export interface AuthContextValue {
  user: AuthUser | null;
  permissions: AuthPermissions | null;
  authDisabled: boolean;
  status: AuthStatus;
  error: AuthError;
  isAuthenticated: boolean;
  isLoading: boolean;
  permissionsLoading: boolean;
  sessionExpired: boolean;
  sessionRedirectCountdown: number | null;
  canUseTool: (tool: string, action: PermissionAction) => boolean;
  canReadEnvironment: (labels: Record<string, string>) => boolean;
  refresh: () => Promise<boolean>;
  handleSessionExpired: () => void;
  dismissSessionExpired: () => void;
  login: () => void;
  logout: () => Promise<void>;
  isAdmin: boolean;
}
