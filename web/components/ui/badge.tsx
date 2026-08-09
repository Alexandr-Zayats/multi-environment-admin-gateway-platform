import { cva, type VariantProps } from 'class-variance-authority';
import type { HTMLAttributes } from 'react';
import { cn } from '../../lib/cn';

export const badgeVariants = cva(
  'inline-flex items-center gap-1.5 rounded-full border px-2.5 py-0.5 text-xs font-medium leading-5',
  {
    variants: {
      tone: {
        neutral: 'border-border-strong bg-surface-input text-content-primary',
        brand: 'border-brand/70 bg-brand-muted/50 text-brand-text',
        success: 'border-status-ok bg-status-ok-dim/70 text-status-ok',
        warning: 'border-status-warning bg-status-warning-dim/70 text-status-warning',
        danger: 'border-status-error bg-status-error-dim/70 text-status-error',
        muted: 'border-surface-border bg-surface text-content-secondary',
      },
    },
    defaultVariants: {
      tone: 'neutral',
    },
  },
);

export type BadgeProps = HTMLAttributes<HTMLSpanElement> & VariantProps<typeof badgeVariants>;

export function Badge({ className, tone, ...props }: BadgeProps) {
  return <span className={cn(badgeVariants({ tone }), className)} {...props} />;
}
