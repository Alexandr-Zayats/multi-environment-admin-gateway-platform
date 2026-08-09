import { useQueryClient } from '@tanstack/react-query';
import { useRouter } from 'next/router';
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react';
import { buildRealtimeEventsURL, SESSION_EXPIRED_EVENT } from './api';
import { zIndex } from '../components/zIndex';

type RealtimeStatus = 'connecting' | 'connected' | 'disconnected' | 'error';
type NotificationSeverity = 'info' | 'success' | 'warning' | 'critical';

type OperationalNotification = {
  id: string;
  severity: NotificationSeverity;
  title: string;
  message: string;
  persistent?: boolean;
  createdAt: number;
};

type RealtimeContextValue = {
  status: RealtimeStatus;
  lastEventAt: number | null;
  notifications: OperationalNotification[];
  notify: (notification: Omit<OperationalNotification, 'id' | 'createdAt'>) => void;
  dismiss: (id: string) => void;
};

const RealtimeContext = createContext<RealtimeContextValue | undefined>(undefined);

const RECONNECT_DELAYS = [1000, 2000, 5000, 10000, 30000];

function invalidateOperationalQueries(queryClient: ReturnType<typeof useQueryClient>) {
  void queryClient.invalidateQueries({ queryKey: ['environments'] });
  void queryClient.invalidateQueries({ queryKey: ['proxy', 'routes'] });
  void queryClient.invalidateQueries({ queryKey: ['environments', 'health'] });
  void queryClient.invalidateQueries({ queryKey: ['discovery', 'diagnostics'] });
}

function notificationTone(severity: NotificationSeverity): string {
  if (severity === 'success') {
    return 'border-emerald-700 bg-emerald-950/90 text-emerald-50';
  }
  if (severity === 'warning') {
    return 'border-yellow-700 bg-yellow-950/90 text-yellow-50';
  }
  if (severity === 'critical') {
    return 'border-red-700 bg-red-950/95 text-red-50';
  }
  return 'border-slate-700 bg-slate-900/95 text-slate-50';
}

export function RealtimeProvider({ children }: { children: ReactNode }) {
  const queryClient = useQueryClient();
  const router = useRouter();
  const [status, setStatus] = useState<RealtimeStatus>('connecting');
  const [lastEventAt, setLastEventAt] = useState<number | null>(null);
  const [notifications, setNotifications] = useState<OperationalNotification[]>([]);

  const dismiss = useCallback((id: string) => {
    setNotifications((current) => current.filter((notification) => notification.id !== id));
  }, []);

  const notify = useCallback(
    (notification: Omit<OperationalNotification, 'id' | 'createdAt'>) => {
      const id = `${Date.now()}-${Math.random().toString(36).slice(2)}`;
      const item = { ...notification, id, createdAt: Date.now() };
      setNotifications((current) => [item, ...current].slice(0, 6));

      if (!notification.persistent) {
        window.setTimeout(() => dismiss(id), notification.severity === 'critical' ? 15000 : 6000);
      }
    },
    [dismiss],
  );

  useEffect(() => {
    if (router.pathname === '/login' || router.pathname === '/auth/callback') {
      setStatus('disconnected');
      return undefined;
    }

    let source: EventSource | null = null;
    let timer: ReturnType<typeof setTimeout> | null = null;
    let attempt = 0;
    let alive = true;

    const handleRealtimeEvent = (event: MessageEvent<string>) => {
      setStatus('connected');
      setLastEventAt(Date.now());
      invalidateOperationalQueries(queryClient);
      try {
        return JSON.parse(event.data) as Record<string, unknown>;
      } catch {
        return {};
      }
    };

    const connect = () => {
      if (!alive) return;
      setStatus('connecting');
      const es = new EventSource(buildRealtimeEventsURL(), { withCredentials: true });
      source = es;

      es.onopen = () => {
        attempt = 0;
        setStatus('connected');
        setLastEventAt(Date.now());
      };

      es.onerror = () => {
        if (!alive || source !== es) return;
        es.close();
        source = null;
        setStatus('error');
        if (attempt === 0) {
          notify({
            severity: 'warning',
            title: 'Realtime stream disconnected',
            message: 'Live dashboard updates are reconnecting.',
          });
        }
        const delay = RECONNECT_DELAYS[Math.min(attempt, RECONNECT_DELAYS.length - 1)];
        attempt += 1;
        timer = setTimeout(connect, delay);
      };

      es.addEventListener('snapshot', (event) => {
        handleRealtimeEvent(event as MessageEvent<string>);
      });
      es.addEventListener('heartbeat', (event) => {
        handleRealtimeEvent(event as MessageEvent<string>);
      });
      es.addEventListener('environment.created', (event) => {
        const payload = handleRealtimeEvent(event as MessageEvent<string>);
        notify({
          severity: 'success',
          title: 'Environment created',
          message: String(payload.environment || 'A new environment was discovered.'),
        });
      });
      es.addEventListener('environment.deleted', (event) => {
        const payload = handleRealtimeEvent(event as MessageEvent<string>);
        notify({
          severity: 'info',
          title: 'Environment deleted',
          message: String(payload.environment || 'An environment was removed.'),
        });
      });
      es.addEventListener('routes.updated', (event) => {
        const payload = handleRealtimeEvent(event as MessageEvent<string>);
        notify({
          severity: 'info',
          title: 'Proxy routes updated',
          message: `${String(payload.active ?? 'Updated')} active route(s).`,
        });
      });
      es.addEventListener('kubernetes.status', (event) => {
        const payload = handleRealtimeEvent(event as MessageEvent<string>);
        const available = Boolean(payload.available);
        notify({
          severity: available ? 'success' : 'critical',
          title: available ? 'Kubernetes reconnected' : 'Kubernetes disconnected',
          message: available
            ? 'Discovery connectivity is healthy again.'
            : String(payload.error || 'Kubernetes API is unavailable.'),
          persistent: !available,
        });
      });
    };

    connect();

    const sessionExpiredListener = () => {
      notify({
        severity: 'warning',
        title: 'Authentication required',
        message: 'Your session expired or the gateway rejected the request.',
      });
    };
    window.addEventListener(SESSION_EXPIRED_EVENT, sessionExpiredListener);

    return () => {
      alive = false;
      if (timer !== null) clearTimeout(timer);
      source?.close();
      window.removeEventListener(SESSION_EXPIRED_EVENT, sessionExpiredListener);
      setStatus('disconnected');
    };
  }, [notify, queryClient, router.pathname]);

  const value = useMemo(
    () => ({ status, lastEventAt, notifications, notify, dismiss }),
    [dismiss, lastEventAt, notifications, notify, status],
  );

  return (
    <RealtimeContext.Provider value={value}>
      {children}
      <ToastViewport notifications={notifications} onDismiss={dismiss} />
    </RealtimeContext.Provider>
  );
}

export function useRealtime() {
  const context = useContext(RealtimeContext);
  if (!context) {
    throw new Error('useRealtime must be used inside RealtimeProvider');
  }
  return context;
}

function ToastViewport({
  notifications,
  onDismiss,
}: {
  notifications: OperationalNotification[];
  onDismiss: (id: string) => void;
}) {
  if (notifications.length === 0) {
    return null;
  }

  return (
    <div
      className="pointer-events-none fixed right-4 top-24 flex w-[min(24rem,calc(100vw-2rem))] flex-col gap-2"
      style={{ zIndex: zIndex.overlay }}
    >
      {notifications.map((notification) => (
        <section
          key={notification.id}
          className={`pointer-events-auto rounded-lg border p-3 shadow-2xl shadow-black/30 ${notificationTone(notification.severity)}`}
        >
          <div className="flex items-start justify-between gap-3">
            <div className="min-w-0">
              <p className="text-sm font-semibold">{notification.title}</p>
              <p className="mt-1 text-xs leading-5 opacity-80">{notification.message}</p>
            </div>
            <button
              type="button"
              onClick={() => onDismiss(notification.id)}
              className="rounded border border-white/10 px-2 py-0.5 text-xs opacity-70 hover:opacity-100"
              aria-label={`Dismiss ${notification.title}`}
            >
              x
            </button>
          </div>
        </section>
      ))}
    </div>
  );
}
