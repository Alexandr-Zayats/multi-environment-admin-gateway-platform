import { Suspense } from 'react';
import { CallbackClient } from './CallbackClient';

function CallbackFallback() {
  return (
    <main className="flex min-h-screen items-center justify-center bg-slate-950 px-4 py-10 text-slate-100">
      <section className="w-full max-w-md rounded-xl border border-slate-800 bg-slate-900/90 p-6 text-center shadow-2xl shadow-black/40 sm:p-8">
        <div className="mx-auto mb-6 flex h-12 w-12 items-center justify-center rounded-lg border border-indigo-500/60 bg-indigo-950 text-lg font-semibold text-indigo-100">
          EP
        </div>
        <div className="mx-auto mb-6 h-10 w-10 animate-spin rounded-full border-2 border-slate-700 border-t-indigo-300" />
        <p className="text-xs font-semibold uppercase tracking-[0.22em] text-slate-400">
          Environment Portal
        </p>
        <h1 className="mt-2 text-2xl font-semibold text-slate-50">Finishing login</h1>
        <p className="mt-3 text-sm leading-6 text-slate-400">Preparing authentication callback.</p>
      </section>
    </main>
  );
}

export default function AuthCallbackPage() {
  return (
    <Suspense fallback={<CallbackFallback />}>
      <CallbackClient />
    </Suspense>
  );
}
