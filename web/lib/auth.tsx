import { useRouter } from 'next/router';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  type ReactNode,
  useState,
} from 'react';
import {
  type AuthPermissions,
  type AuthContextValue,
  type AuthError,
  type AuthStatus,
  type AuthUser,
  type PermissionAction,
} from '../types/auth';
import { DevelopmentModeBanner } from '../components/DevelopmentModeBanner';
import { Modal } from '../components/ui';
import { apiUrl, ApiError, isUnauthorizedStatus } from './api-client';
import { getPermissions, SESSION_EXPIRED_EVENT } from './api';
import { isAbortError } from './abort.mjs';

const TEAM_LABEL_KEYS = ['envpilot.io/team', 'envpilot.io/owner'];

type AuthProviderProps = {
  children: ReactNode;
};

const AuthContext = createContext<AuthContextValue | undefined>(undefined);

const initialAuthState = {
  user: null,
  permissions: null as AuthPermissions | null,
  authDisabled: false,
  status: 'idle' as AuthStatus,
  error: null as AuthError,
};

const noAuthUser: AuthUser = {
  email: 'local@admin-gateway',
  name: 'Local admin',
  avatar: '',
};

const noAuthPermissions: AuthPermissions = {
  email: noAuthUser.email,
  role: 'admin',
  roles: ['admin'],
  teams: ['*'],
  ownershipLabelKey: 'envpilot.io/team',
  canViewAllEnvironments: true,
  permissions: {
    mysql: { read: true, launch: true },
    mongodb: { read: true, launch: true },
    rabbitmq: { read: true, launch: true },
    redis: { read: true, launch: true },
    'admin-ui': { read: true, launch: true },
    logs: { read: true, launch: false },
  },
};

const SESSION_REDIRECT_SECONDS = 12;

function parseApiError(response: Response): Promise<string> {
  return response
    .text()
    .then((raw) => {
      if (!raw) {
        return `Request failed with status ${response.status}`;
      }

      try {
        const payload = JSON.parse(raw);
        if (payload && typeof payload.error === 'string') {
          return payload.error;
        }
      } catch {
        // ignore
      }

      return raw;
    })
    .catch(() => `Request failed with status ${response.status}`);
}

export function AuthProvider({ children }: AuthProviderProps) {
  const [user, setUser] = useState<AuthUser | null>(initialAuthState.user);
  const [permissions, setPermissions] = useState<AuthPermissions | null>(
    initialAuthState.permissions,
  );
  const [authDisabled, setAuthDisabled] = useState(initialAuthState.authDisabled);
  const [status, setStatus] = useState<AuthStatus>(initialAuthState.status);
  const [error, setError] = useState<AuthError>(initialAuthState.error);
  const [permissionsLoading, setPermissionsLoading] = useState(false);
  const [sessionExpired, setSessionExpired] = useState(false);
  const [sessionRedirectCountdown, setSessionRedirectCountdown] = useState<number | null>(null);
  const userRef = useRef<AuthUser | null>(null);
  const router = useRouter();

  useEffect(() => {
    userRef.current = user;
  }, [user]);

  const clearAuthState = useCallback(() => {
    setUser(null);
    setPermissions(null);
    setAuthDisabled(false);
  }, []);

  const isAuthPage = useCallback(() => {
    return router.pathname === '/login' || router.pathname === '/auth/callback';
  }, [router.pathname]);

  const handleSessionExpired = useCallback(() => {
    if (authDisabled || isAuthPage()) {
      return;
    }
    if (sessionExpired) {
      return;
    }

    clearAuthState();
    setPermissionsLoading(false);
    setStatus('unauthenticated');
    setError('Session expired');
    setSessionExpired(true);
    setSessionRedirectCountdown(SESSION_REDIRECT_SECONDS);
  }, [authDisabled, clearAuthState, isAuthPage, sessionExpired]);

  const dismissSessionExpired = useCallback(() => {
    setSessionExpired(false);
    setSessionRedirectCountdown(null);
  }, []);

  const setNoAuthState = useCallback(() => {
    setUser(noAuthUser);
    setPermissions(noAuthPermissions);
    setAuthDisabled(true);
    setPermissionsLoading(false);
    setStatus('authenticated');
  }, []);

  const refresh = useCallback(async (): Promise<boolean> => {
    setStatus('loading');
    setPermissionsLoading(true);
    setError(null);

    try {
      const response = await fetch(apiUrl('/me'), {
        method: 'GET',
        credentials: 'include',
      });

      if (response.status === 501) {
        setNoAuthState();
        return true;
      }

      if (isUnauthorizedStatus(response.status)) {
        if (userRef.current) {
          handleSessionExpired();
          return false;
        }
        clearAuthState();
        setStatus('unauthenticated');
        return false;
      }

      if (!response.ok) {
        const message = await parseApiError(response);
        clearAuthState();
        setError(message);
        setStatus('error');
        return false;
      }

      const me = (await response.json()) as AuthUser;
      let userPermissions: AuthPermissions | null = null;
      try {
        userPermissions = await getPermissions();
      } catch (permissionsError) {
        if (permissionsError instanceof ApiError && isUnauthorizedStatus(permissionsError.status)) {
          handleSessionExpired();
          setPermissionsLoading(false);
          return false;
        }

        setError(
          permissionsError instanceof Error
            ? permissionsError.message
            : 'Unable to load permissions',
        );
        setUser(me);
        setPermissions(null);
        setPermissionsLoading(false);
        setStatus('authenticated');
        return true;
      }

      setUser(me);
      setAuthDisabled(false);
      setPermissions(userPermissions);
      setPermissionsLoading(false);
      setSessionExpired(false);
      setSessionRedirectCountdown(null);
      setStatus('authenticated');
      return true;
    } catch (error) {
      if (isAbortError(error)) {
        setPermissionsLoading(false);
        setStatus(userRef.current ? 'authenticated' : 'idle');
        return false;
      }

      clearAuthState();
      if (error instanceof ApiError && isUnauthorizedStatus(error.status)) {
        setStatus('unauthenticated');
      } else {
        setError(
          error instanceof Error ? error.message : 'Unable to validate authentication session',
        );
        setStatus('error');
      }
      setPermissionsLoading(false);
      return false;
    }
  }, [clearAuthState, handleSessionExpired, setNoAuthState]);

  const canUseTool = useCallback(
    (tool: string, action: PermissionAction) => {
      const toolPerm = permissions?.permissions?.[tool];
      if (!toolPerm) {
        return false;
      }

      return action === 'launch' ? Boolean(toolPerm.launch) : Boolean(toolPerm.read);
    },
    [permissions],
  );

  const isAdmin = useMemo(
    () => Boolean(permissions?.canViewAllEnvironments) || permissions?.role === 'admin',
    [permissions],
  );

  const canReadEnvironment = useCallback(
    (labels: Record<string, string>) => {
      if (!permissions) {
        return false;
      }

      if (isAdmin) {
        return true;
      }

      const configuredKey = permissions.ownershipLabelKey;
      const owner = configuredKey
        ? labels?.[configuredKey]
        : TEAM_LABEL_KEYS.map((key) => labels?.[key]).find(Boolean);
      if (!owner) {
        return false;
      }

      const normalizedOwner = owner.trim().toLowerCase();
      const teams = permissions.teams.map((team) => team.trim().toLowerCase());
      return teams.includes('*') || teams.includes(normalizedOwner);
    },
    [isAdmin, permissions],
  );

  const login = useCallback(() => {
    setSessionExpired(false);
    setSessionRedirectCountdown(null);
    if (authDisabled) {
      void router.push('/');
      return;
    }
    window.location.href = apiUrl('/auth/login');
  }, [authDisabled, router]);

  useEffect(() => {
    const listener = () => handleSessionExpired();
    window.addEventListener(SESSION_EXPIRED_EVENT, listener);
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, listener);
  }, [handleSessionExpired]);

  useEffect(() => {
    if (!sessionExpired || sessionRedirectCountdown === null) {
      return;
    }

    if (sessionRedirectCountdown <= 0) {
      void router.replace('/login?reason=session_expired');
      return;
    }

    const timeout = window.setTimeout(() => {
      setSessionRedirectCountdown((current) =>
        current === null ? null : Math.max(0, current - 1),
      );
    }, 1000);

    return () => window.clearTimeout(timeout);
  }, [router, sessionExpired, sessionRedirectCountdown]);

  useEffect(() => {
    const handleRouteChange = () => {
      dismissSessionExpired();
    };

    router.events.on('routeChangeStart', handleRouteChange);
    return () => router.events.off('routeChangeStart', handleRouteChange);
  }, [dismissSessionExpired, router.events]);

  const logout = useCallback(async () => {
    if (authDisabled) {
      setError(null);
      setNoAuthState();
      await router.push('/');
      return;
    }

    setError(null);
    setStatus('loading');

    try {
      const csrfResponse = await fetch(apiUrl('/auth/csrf'), {
        method: 'GET',
        credentials: 'include',
      });
      if (!csrfResponse.ok) {
        throw new Error(await parseApiError(csrfResponse));
      }
      const csrfPayload = (await csrfResponse.json()) as { token?: string };
      const csrfToken = csrfPayload?.token;

      if (!csrfToken) {
        throw new Error('Missing CSRF token');
      }

      const response = await fetch(apiUrl('/auth/logout'), {
        method: 'POST',
        credentials: 'include',
        headers: {
          'Content-Type': 'application/json',
          'X-CSRF-Token': csrfToken,
        },
      });

      if (!response.ok && !isUnauthorizedStatus(response.status)) {
        throw new Error(await parseApiError(response));
      }

      clearAuthState();
      setStatus('unauthenticated');
      await router.push('/login');
    } catch (err) {
      if (isAbortError(err)) {
        setStatus(userRef.current ? 'authenticated' : 'idle');
        return;
      }
      setError(err instanceof Error ? err.message : 'Logout failed');
      setStatus('error');
      throw err;
    }
  }, [authDisabled, clearAuthState, router, setNoAuthState]);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const value = useMemo(
    () => ({
      user,
      permissions,
      authDisabled,
      status,
      error,
      isAuthenticated: status === 'authenticated' && user !== null,
      isLoading: status === 'loading' || status === 'idle',
      permissionsLoading,
      sessionExpired,
      sessionRedirectCountdown,
      canUseTool,
      canReadEnvironment,
      refresh,
      handleSessionExpired,
      dismissSessionExpired,
      login,
      logout,
      isAdmin,
    }),
    [
      authDisabled,
      canUseTool,
      canReadEnvironment,
      error,
      isAdmin,
      login,
      logout,
      permissions,
      permissionsLoading,
      refresh,
      handleSessionExpired,
      dismissSessionExpired,
      sessionExpired,
      sessionRedirectCountdown,
      status,
      user,
    ],
  );

  return (
    <AuthContext.Provider value={value}>
      <DevelopmentModeBanner visible={authDisabled} />
      {children}
      <SessionExpiredModal />
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const context = useContext(AuthContext);
  if (!context) {
    throw new Error('useAuth must be used inside AuthProvider');
  }

  return context;
}

function SessionExpiredModal() {
  const { dismissSessionExpired, sessionExpired, sessionRedirectCountdown, login } = useAuth();

  if (!sessionExpired) {
    return null;
  }

  return (
    <Modal
      open={sessionExpired}
      title="Session expired"
      actionLabel="Re-authenticate"
      onAction={login}
      onClose={dismissSessionExpired}
    >
      <div>
        <div className="mx-auto mb-5 flex h-12 w-12 items-center justify-center rounded-full border border-yellow-700 bg-yellow-950/60 text-yellow-200">
          !
        </div>
        <p className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">
          Environment Portal
        </p>
        <p className="mt-3 text-sm leading-6 text-slate-400">
          Your gateway session is no longer valid. Re-authenticate to continue using environment
          tools.
        </p>
        <div className="mt-5 rounded-lg border border-slate-800 bg-slate-950/60 px-4 py-3 text-sm text-slate-300">
          Redirecting to login
          {sessionRedirectCountdown === null ? '' : ` in ${sessionRedirectCountdown}s`}.
        </div>
      </div>
    </Modal>
  );
}
