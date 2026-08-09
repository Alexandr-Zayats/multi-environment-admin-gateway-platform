import type { ReactNode } from 'react';

import { Button } from './ui';

export function ErrorBanner({
  title,
  message,
  action,
}: {
  title: string;
  message: ReactNode;
  action?: {
    label: string;
    onClick: () => void;
  };
}) {
  return (
    <div className="rounded-xl border border-red-700 bg-red-950/40 p-4 text-sm text-red-100">
      <p className="font-semibold">{title}</p>
      <div className="mt-1 text-red-200">{message}</div>
      {action ? (
        <Button type="button" variant="danger" size="sm" className="mt-3" onClick={action.onClick}>
          {action.label}
        </Button>
      ) : null}
    </div>
  );
}
