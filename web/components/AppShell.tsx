import type { ReactNode } from 'react';
import { OverlayDiagnostics } from './OverlayDiagnostics';
import { OverlayManager } from './OverlayManager';

export function AppShell({ children }: { children: ReactNode }) {
  return (
    <OverlayManager>
      {children}
      <OverlayDiagnostics />
    </OverlayManager>
  );
}
