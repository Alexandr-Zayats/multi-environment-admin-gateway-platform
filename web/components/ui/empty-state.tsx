import type { ReactNode } from 'react';
import { Button } from './button';
import { Card, CardBody } from './card';

type EmptyStateAction = {
  label: string;
  onClick?: () => void;
  href?: string;
  variant?: 'primary' | 'secondary';
};

export function EmptyState({
  title,
  message,
  guidance,
  actions,
  icon,
}: {
  title: string;
  message: string;
  guidance?: string;
  actions?: EmptyStateAction[];
  icon?: ReactNode;
}) {
  return (
    <Card className="border-dashed bg-surface/60">
      <CardBody className="px-6 py-10 text-center">
        <div className="mx-auto mb-4 flex h-10 w-10 items-center justify-center rounded-card border border-surface-border bg-surface-input text-content-secondary">
          {icon || null}
        </div>
        <h3 className="text-base font-semibold text-content-primary">{title}</h3>
        <p className="mx-auto mt-2 max-w-xl text-sm text-content-secondary">{message}</p>
        {guidance ? (
          <p className="mx-auto mt-3 max-w-xl text-xs leading-5 text-content-muted">{guidance}</p>
        ) : null}
        {actions && actions.length > 0 ? (
          <div className="mt-5 flex flex-wrap justify-center gap-2">
            {actions.map((action) => {
              const variant = action.variant === 'secondary' ? 'secondary' : 'primary';
              if (action.href) {
                return (
                  <a
                    key={action.label}
                    href={action.href}
                    className={
                      variant === 'secondary'
                        ? 'inline-flex h-10 items-center justify-center rounded-md border border-surface-border bg-surface-input px-3 text-sm font-medium text-content-primary hover:border-border-strong'
                        : 'inline-flex h-10 items-center justify-center rounded-md border border-brand bg-brand-muted/70 px-3 text-sm font-medium text-brand-text hover:border-brand-hover'
                    }
                  >
                    {action.label}
                  </a>
                );
              }

              return (
                <Button key={action.label} type="button" onClick={action.onClick} variant={variant}>
                  {action.label}
                </Button>
              );
            })}
          </div>
        ) : null}
      </CardBody>
    </Card>
  );
}
