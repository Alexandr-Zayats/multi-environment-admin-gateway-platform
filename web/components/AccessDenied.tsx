import { type ReactNode } from 'react';

type AccessDeniedProps = {
  title?: string;
  message?: string;
  details?: ReactNode;
};

export function AccessDenied({
  title = 'Access denied',
  message = 'You do not have permission to access this resource.',
  details,
}: AccessDeniedProps) {
  return (
    <section className="rounded-xl border border-rose-700 bg-rose-950/30 p-4 md:p-6">
      <h2 className="text-lg font-medium text-rose-200">{title}</h2>
      <p className="mt-2 text-sm text-rose-100">{message}</p>
      {details ? <p className="mt-2 text-sm text-rose-200">{details}</p> : null}
    </section>
  );
}
