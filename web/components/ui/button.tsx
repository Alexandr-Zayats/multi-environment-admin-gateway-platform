import { cva, type VariantProps } from 'class-variance-authority';
import type { ButtonHTMLAttributes } from 'react';
import { cn } from '../../lib/cn';

export const buttonVariants = cva(
  'inline-flex items-center justify-center rounded-md border font-medium transition focus:outline-none focus:ring-2 focus:ring-brand/60 disabled:pointer-events-none disabled:opacity-50',
  {
    variants: {
      variant: {
        primary: 'border-brand bg-brand-muted/70 text-brand-text hover:border-brand-hover',
        secondary:
          'border-surface-border bg-surface-input text-content-primary hover:border-border-strong',
        ghost:
          'border-transparent bg-transparent text-content-secondary hover:bg-surface-hover hover:text-content-primary',
        danger:
          'border-status-error bg-status-error-dim/70 text-content-primary hover:border-status-error',
      },
      size: {
        sm: 'h-8 px-2.5 text-xs',
        md: 'h-10 px-3 text-sm',
        lg: 'h-11 px-4 text-sm',
      },
    },
    defaultVariants: {
      variant: 'secondary',
      size: 'md',
    },
  },
);

export type ButtonProps = ButtonHTMLAttributes<HTMLButtonElement> &
  VariantProps<typeof buttonVariants>;

export function Button({ className, variant, size, ...props }: ButtonProps) {
  return <button className={cn(buttonVariants({ variant, size }), className)} {...props} />;
}
