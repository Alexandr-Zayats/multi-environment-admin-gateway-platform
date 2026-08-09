import type { InputHTMLAttributes, SelectHTMLAttributes } from 'react';
import { cn } from '../../lib/cn';

export function FilterField({
  label,
  className,
  ...props
}: InputHTMLAttributes<HTMLInputElement> & { label: string }) {
  return (
    <label className={cn('flex flex-col gap-1', className)}>
      <span className="text-xs font-semibold text-slate-300">{label}</span>
      <input
        className="rounded-md border border-slate-700 bg-slate-950 px-3 py-2 text-slate-100 outline-none transition focus:border-indigo-500"
        {...props}
      />
    </label>
  );
}

export function SelectField({
  label,
  className,
  ...props
}: SelectHTMLAttributes<HTMLSelectElement> & { label: string }) {
  return (
    <label className={cn('flex items-center gap-2 text-sm', className)}>
      <span className="text-slate-400">{label}</span>
      <select
        className="rounded-md border border-slate-700 bg-slate-950 px-2 py-1 text-slate-100 outline-none transition focus:border-indigo-500"
        {...props}
      />
    </label>
  );
}
