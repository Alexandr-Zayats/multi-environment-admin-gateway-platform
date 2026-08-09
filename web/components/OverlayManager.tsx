import { useRouter } from 'next/router';
import {
  createContext,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from 'react';
import { zIndex } from './zIndex';

export const OVERLAY_CLEANUP_EVENT = 'envportal:overlay-cleanup';

type OverlayContextValue = {
  portalElement: HTMLElement | null;
  cleanupOverlays: () => void;
};

const OverlayContext = createContext<OverlayContextValue | undefined>(undefined);

function restoreDocumentInteraction() {
  document.body.style.overflow = '';
  document.documentElement.style.overflow = '';
  document.body.style.pointerEvents = '';
  document.documentElement.style.pointerEvents = '';
}

function sanitizeHiddenOverlayPointerEvents() {
  let sanitized = 0;
  document.querySelectorAll<HTMLElement>('[data-envportal-overlay]').forEach((element) => {
    const style = window.getComputedStyle(element);
    const opacity = Number.parseFloat(style.opacity || '1');
    const hidden = style.display === 'none' || style.visibility === 'hidden' || opacity === 0;

    if (hidden && style.pointerEvents !== 'none') {
      element.style.pointerEvents = 'none';
      sanitized += 1;
    }
  });

  return sanitized;
}

export function OverlayManager({ children }: { children: ReactNode }) {
  const router = useRouter();
  const portalRef = useRef<HTMLDivElement | null>(null);
  const [portalElement, setPortalElement] = useState<HTMLElement | null>(null);

  useEffect(() => {
    setPortalElement(portalRef.current);
  }, []);

  const cleanupOverlays = useMemo(
    () => () => {
      window.dispatchEvent(new Event(OVERLAY_CLEANUP_EVENT));
      restoreDocumentInteraction();
      sanitizeHiddenOverlayPointerEvents();
      window.requestAnimationFrame(() => {
        restoreDocumentInteraction();
        sanitizeHiddenOverlayPointerEvents();
      });
    },
    [],
  );

  useEffect(() => {
    if (process.env.NODE_ENV === 'production') {
      return undefined;
    }

    window.__envPortalOverlayDebug = {
      ...(window.__envPortalOverlayDebug || {}),
      cleanup: cleanupOverlays,
      sanitize: sanitizeHiddenOverlayPointerEvents,
    };

    return () => {
      if (window.__envPortalOverlayDebug) {
        delete window.__envPortalOverlayDebug.cleanup;
        delete window.__envPortalOverlayDebug.sanitize;
      }
    };
  }, [cleanupOverlays]);

  useEffect(() => {
    const handleRouteCleanup = () => cleanupOverlays();

    router.events.on('routeChangeStart', handleRouteCleanup);
    router.events.on('hashChangeStart', handleRouteCleanup);

    return () => {
      router.events.off('routeChangeStart', handleRouteCleanup);
      router.events.off('hashChangeStart', handleRouteCleanup);
      cleanupOverlays();
    };
  }, [cleanupOverlays, router.events]);

  const value = useMemo(
    () => ({ portalElement, cleanupOverlays }),
    [cleanupOverlays, portalElement],
  );

  return (
    <OverlayContext.Provider value={value}>
      <div className="relative isolate min-h-screen" data-envportal-shell-root="">
        {children}
      </div>
      <div
        ref={portalRef}
        id="envportal-overlay-root"
        data-envportal-overlay-root=""
        className="pointer-events-none fixed inset-0"
        style={{ zIndex: zIndex.overlay }}
        aria-live="polite"
      />
    </OverlayContext.Provider>
  );
}

export function useOverlayManager() {
  const context = useContext(OverlayContext);
  if (!context) {
    throw new Error('useOverlayManager must be used inside OverlayManager');
  }
  return context;
}
