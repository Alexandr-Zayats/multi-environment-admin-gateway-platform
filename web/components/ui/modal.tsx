import type { ReactNode } from 'react';
import { useEffect, useState } from 'react';
import { createPortal } from 'react-dom';
import { OVERLAY_CLEANUP_EVENT, useOverlayManager } from '../OverlayManager';
import { Button } from './button';

export function Modal({
  open,
  title,
  children,
  actionLabel,
  onAction,
  onClose,
}: {
  open: boolean;
  title: string;
  children: ReactNode;
  actionLabel?: string;
  onAction?: () => void;
  onClose?: () => void;
}) {
  const { portalElement } = useOverlayManager();
  const [mounted, setMounted] = useState(false);

  useEffect(() => {
    setMounted(true);
  }, []);

  useEffect(() => {
    if (!open) {
      return undefined;
    }

    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        onClose?.();
      }
    };
    const onOverlayCleanup = () => onClose?.();

    window.addEventListener('keydown', onKeyDown);
    window.addEventListener(OVERLAY_CLEANUP_EVENT, onOverlayCleanup);

    return () => {
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener(OVERLAY_CLEANUP_EVENT, onOverlayCleanup);
      document.body.style.overflow = previousOverflow;
    };
  }, [onClose, open]);

  if (!mounted || !open || !portalElement) {
    return null;
  }

  return createPortal(
    <div
      className="pointer-events-auto fixed inset-0 flex items-center justify-center bg-slate-950/80 px-4 text-slate-100"
      data-envportal-overlay="modal"
      role="presentation"
      onMouseDown={(event) => {
        if (event.target === event.currentTarget) {
          onClose?.();
        }
      }}
    >
      <section
        className="pointer-events-auto w-full max-w-md rounded-lg border border-slate-800 bg-slate-900 p-6 text-center shadow-2xl shadow-black/50"
        role="dialog"
        aria-modal="true"
        aria-labelledby="envportal-modal-title"
      >
        <h2 id="envportal-modal-title" className="text-xl font-semibold text-slate-50">
          {title}
        </h2>
        <div className="mt-3 text-sm leading-6 text-slate-400">{children}</div>
        {actionLabel && onAction ? (
          <Button type="button" onClick={onAction} variant="primary" className="mt-5 w-full">
            {actionLabel}
          </Button>
        ) : null}
      </section>
    </div>,
    portalElement,
  );
}
