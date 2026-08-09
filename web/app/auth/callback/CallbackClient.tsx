'use client';

import { useRouter, useSearchParams } from 'next/navigation';
import { useEffect, useMemo, useState } from 'react';
import { isAbortError } from '../../../lib/abort.mjs';
import { apiUrl } from '../../../lib/api-client';

type CallbackState = 'loading' | 'access-denied' | 'error';

function errorState(
  code: string | null,
  reason: string | null,
): { state: CallbackState; message: string } {
  const input = `${code || ''} ${reason || ''}`.toLowerCase();
  if (!input.trim()) {
    return {
      state: 'error',
      message: 'Failed to validate login session. Please retry sign in.',
    };
  }

  if (
    input.includes('domain') ||
    input.includes('denied') ||
    input.includes('forbidden') ||
    input.includes('not_authorized')
  ) {
    return {
      state: 'access-denied',
      message: 'This account is not authorized for Environment Portal access.',
    };
  }

  if (input.includes('state') || input.includes('expired') || input.includes('session')) {
    return {
      state: 'error',
      message:
        'The authentication request expired or no longer matches this browser session. Start sign in again.',
    };
  }

  if (input.includes('invalid') || input.includes('missing')) {
    return {
      state: 'error',
      message: 'The authentication callback is invalid. Start sign in again.',
    };
  }

  return {
    state: 'error',
    message: reason || code || 'Authentication could not be completed.',
  };
}

function ProgressSteps({ state }: { state: CallbackState }) {
  const items = [
    { label: 'OAuth callback received', done: true },
    { label: 'Validating gateway session', done: state !== 'error' && state !== 'access-denied' },
    { label: 'Redirecting to portal', done: false },
  ];

  return (
    <div className="mt-6 space-y-2 rounded-lg border border-slate-800 bg-slate-950/60 px-4 py-3 text-left text-sm">
      {items.map((item) => (
        <div key={item.label} className="flex items-center gap-3 text-slate-300">
          <span
            className={`h-2.5 w-2.5 rounded-full ${item.done ? 'bg-emerald-400' : 'bg-slate-700'}`}
          />
          {item.label}
        </div>
      ))}
    </div>
  );
}

function CallbackShell({
  title,
  message,
  state,
  onRetry,
}: {
  title: string;
  message: string;
  state: CallbackState;
  onRetry: () => void;
}) {
  const isLoading = state === 'loading';
  const isAccessDenied = state === 'access-denied';

  return (
    <main className="flex min-h-screen items-center justify-center bg-slate-950 px-4 py-10 text-slate-100">
      <section className="w-full max-w-md rounded-xl border border-slate-800 bg-slate-900/90 p-6 text-center shadow-2xl shadow-black/40 sm:p-8">
        <div className="mx-auto mb-6 flex h-12 w-12 items-center justify-center rounded-lg border border-indigo-500/60 bg-indigo-950 text-lg font-semibold text-indigo-100">
          EP
        </div>
        {isLoading ? (
          <div className="mx-auto mb-6 h-10 w-10 animate-spin rounded-full border-2 border-slate-700 border-t-indigo-300" />
        ) : (
          <div
            className={`mx-auto mb-6 flex h-10 w-10 items-center justify-center rounded-full border ${
              isAccessDenied
                ? 'border-yellow-700 bg-yellow-950/50 text-yellow-200'
                : 'border-red-700 bg-red-950/50 text-red-200'
            }`}
          >
            !
          </div>
        )}
        <p className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">
          Environment Portal
        </p>
        <h1 className="mt-2 text-2xl font-semibold text-slate-50">{title}</h1>
        <p className="mt-3 text-sm leading-6 text-slate-400">{message}</p>
        <ProgressSteps state={state} />
        {!isLoading ? (
          <div className="mt-5 grid gap-3">
            <button
              type="button"
              onClick={onRetry}
              className="w-full rounded-lg border border-indigo-500 bg-indigo-950/60 px-4 py-3 text-sm font-semibold text-indigo-100 hover:border-indigo-300"
            >
              Retry sign in
            </button>
            <a href="/login" className="text-sm text-slate-400 hover:text-slate-200">
              Back to sign in
            </a>
          </div>
        ) : null}
      </section>
    </main>
  );
}

export function CallbackClient() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const [state, setState] = useState<CallbackState>('loading');
  const [message, setMessage] = useState(
    'The identity provider returned your account. The gateway is validating the session now.',
  );
  const code = searchParams?.get('error') || null;
  const reason = searchParams?.get('reason') || null;
  const derivedError = useMemo(() => errorState(code, reason), [code, reason]);

  useEffect(() => {
    if (code || reason) {
      setState(derivedError.state);
      setMessage(derivedError.message);
      return;
    }

    let canceled = false;
    void (async () => {
      setState('loading');
      setMessage(
        'The identity provider returned your account. The gateway is validating the session now.',
      );

      try {
        const response = await fetch(apiUrl('/me'), {
          method: 'GET',
          credentials: 'include',
        });

        if (canceled) {
          return;
        }

        if (response.ok || response.status === 501) {
          router.replace('/');
          return;
        }

        if (response.status === 401 || response.status === 403) {
          setState('access-denied');
          setMessage(
            'Your browser reached the callback page, but the gateway session is not authorized.',
          );
          return;
        }

        setState('error');
        setMessage(`The gateway could not validate your session. API returned ${response.status}.`);
      } catch (error) {
        if (canceled) {
          return;
        }
        if (isAbortError(error)) {
          return;
        }
        setState('error');
        setMessage(
          error instanceof Error
            ? error.message
            : 'Network failure while validating the gateway session.',
        );
      }
    })();

    return () => {
      canceled = true;
    };
  }, [code, derivedError.message, derivedError.state, reason, router]);

  return (
    <CallbackShell
      title={
        state === 'loading'
          ? 'Finishing login'
          : state === 'access-denied'
            ? 'Access denied'
            : 'Authentication failed'
      }
      message={message}
      state={state}
      onRetry={() => {
        window.location.href = apiUrl('/auth/login');
      }}
    />
  );
}
