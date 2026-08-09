import { Suspense } from 'react';
import { LoginClient } from './LoginClient';

function LoginFallback() {
  return (
    <main className="flex min-h-screen items-center justify-center bg-slate-950 px-4 py-10 text-slate-100">
      <section className="w-full max-w-md rounded-xl border border-slate-800 bg-slate-900/90 p-6 shadow-2xl shadow-black/40 sm:p-8">
        <div className="mb-4 inline-flex h-11 w-11 items-center justify-center rounded-lg border border-indigo-500/60 bg-indigo-950 text-lg font-semibold text-indigo-100">
          EP
        </div>
        <p className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">
          Environment Portal
        </p>
        <h1 className="mt-2 text-2xl font-semibold text-slate-50">Admin Gateway</h1>
        <div className="mt-6 h-10 animate-pulse rounded-lg bg-slate-800" />
        <div className="mt-3 h-12 animate-pulse rounded-lg bg-slate-800" />
      </section>
    </main>
  );
}

export default function LoginPage() {
  return (
    <Suspense fallback={<LoginFallback />}>
      <LoginClient />
    </Suspense>
  );
}
