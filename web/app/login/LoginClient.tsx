'use client';

import { useRouter, useSearchParams } from 'next/navigation';
import { useEffect, useMemo, useState } from 'react';
import { DevelopmentModeBanner } from '../../components/DevelopmentModeBanner';
import { isAbortError } from '../../lib/abort.mjs';
import { apiUrl } from '../../lib/api-client';

type AuthStatus = 'checking' | 'required' | 'authenticated' | 'disabled' | 'error';
type AuthProvider = {
  name: string;
  displayName?: string;
  default?: boolean;
  enabled?: boolean;
};

function statusLabel(status: AuthStatus): string {
  if (status === 'checking') {
    return 'Checking session';
  }
  if (status === 'authenticated') {
    return 'Authenticated';
  }
  if (status === 'disabled') {
    return 'Authentication disabled';
  }
  if (status === 'error') {
    return 'Authentication error';
  }
  return 'Authentication required';
}

function parseAuthError(raw: string | null): string | null {
  if (!raw) {
    return null;
  }

  const normalized = raw.toLowerCase();
  if (
    normalized.includes('domain') ||
    normalized.includes('unauthorized') ||
    normalized.includes('forbidden')
  ) {
    return 'This account is not authorized for Environment Portal access.';
  }
  if (normalized.includes('state') || normalized.includes('expired')) {
    return 'The sign-in session expired. Start sign in again.';
  }
  return 'Authentication failed. Please retry.';
}

export function LoginClient() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const [status, setStatus] = useState<AuthStatus>('checking');
  const [error, setError] = useState<string | null>(null);
  const [providers, setProviders] = useState<AuthProvider[]>([]);
  const [defaultProvider, setDefaultProvider] = useState<string>('google');
  const queryError = useMemo(
    () => parseAuthError(searchParams?.get('error') || searchParams?.get('reason') || null),
    [searchParams],
  );
  const isSubmitting = status === 'checking';

  useEffect(() => {
    let canceled = false;

    void (async () => {
      setStatus('checking');
      setError(null);

      try {
        const providersResponse = await fetch(apiUrl('/auth/providers'), {
          method: 'GET',
          credentials: 'include',
        });
        if (!canceled && providersResponse.ok) {
          const payload = (await providersResponse.json()) as {
            defaultProvider?: string;
            providers?: AuthProvider[];
          };
          setProviders(Array.isArray(payload.providers) ? payload.providers : []);
          if (payload.defaultProvider) {
            setDefaultProvider(payload.defaultProvider);
          }
        }

        const response = await fetch(apiUrl('/me'), {
          method: 'GET',
          credentials: 'include',
        });

        if (canceled) {
          return;
        }

        if (response.ok || response.status === 501) {
          setStatus(response.status === 501 ? 'disabled' : 'authenticated');
          router.replace('/');
          return;
        }

        if (response.status === 401 || response.status === 403) {
          setStatus('required');
          return;
        }

        setStatus('error');
        setError(`Unable to validate session. API returned ${response.status}.`);
      } catch (err) {
        if (canceled) {
          return;
        }
        if (isAbortError(err)) {
          return;
        }
        setStatus('error');
        setError(err instanceof Error ? err.message : 'Unable to validate authentication session.');
      }
    })();

    return () => {
      canceled = true;
    };
  }, [router]);

  const startLogin = (provider?: string) => {
    if (status === 'disabled') {
      router.replace('/');
      return;
    }
    const selected = provider || defaultProvider;
    const suffix = selected ? `?provider=${encodeURIComponent(selected)}` : '';
    window.location.href = apiUrl(`/auth/login${suffix}`);
  };

  const loginProviders =
    providers.length > 0
      ? providers
      : [{ name: defaultProvider, displayName: 'Google', default: true }];

  return (
    <main className="flex min-h-screen items-center justify-center bg-slate-950 px-4 py-10 text-slate-100">
      <DevelopmentModeBanner visible={status === 'disabled'} />
      <section className="w-full max-w-md rounded-xl border border-slate-800 bg-slate-900/90 p-6 shadow-2xl shadow-black/40 sm:p-8">
        <div className="mb-8 flex items-start justify-between gap-4">
          <div>
            <div className="mb-4 inline-flex h-11 w-11 items-center justify-center rounded-lg border border-indigo-500/60 bg-indigo-950 text-lg font-semibold text-indigo-100">
              EP
            </div>
            <p className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">
              Environment Portal
            </p>
            <h1 className="mt-2 text-2xl font-semibold tracking-normal text-slate-50">
              Admin Gateway
            </h1>
            <p className="mt-3 text-sm leading-6 text-slate-400">
              Secure access to environment admin tools, service consoles, and operational
              diagnostics.
            </p>
          </div>
          <span className="shrink-0 rounded-full border border-emerald-700 bg-emerald-950/50 px-3 py-1 text-xs font-medium text-emerald-200">
            VPN only
          </span>
        </div>

        <div className="mb-5 rounded-lg border border-slate-800 bg-slate-950/60 px-4 py-3">
          <div className="flex items-center justify-between gap-3">
            <span className="text-sm text-slate-400">Status</span>
            <span className="rounded-full border border-slate-700 px-3 py-1 text-xs text-slate-200">
              {statusLabel(status)}
            </span>
          </div>
        </div>

        {queryError || error ? (
          <div className="mb-5 rounded-lg border border-red-800 bg-red-950/40 px-4 py-3 text-sm text-red-100">
            {queryError || error}
          </div>
        ) : null}

        <div className="grid gap-3">
          {loginProviders.map((provider) => {
            const label = provider.displayName || provider.name;
            const enabled = provider.enabled !== false;
            return (
              <button
                key={provider.name}
                type="button"
                disabled={isSubmitting || !enabled}
                onClick={() => startLogin(provider.name)}
                className="flex w-full items-center justify-center gap-3 rounded-lg border border-slate-700 bg-slate-50 px-4 py-3 text-sm font-semibold text-slate-950 transition hover:bg-white disabled:cursor-not-allowed disabled:opacity-60"
              >
                <span className="flex h-5 w-5 items-center justify-center rounded-full bg-white text-sm font-bold text-slate-800">
                  {label.slice(0, 1).toUpperCase()}
                </span>
                {isSubmitting
                  ? 'Checking session...'
                  : enabled
                    ? `Sign in with ${label}`
                    : `${label} not configured`}
              </button>
            );
          })}
        </div>

        <p className="mt-5 text-center text-xs leading-5 text-slate-500">
          Access is limited to approved accounts and internal network paths.
        </p>
      </section>
    </main>
  );
}
