import { useEffect } from 'react';
import { isPointerEventsTrap } from '../lib/overlaySafety.mjs';

type OverlaySnapshot = {
  selector: string;
  zIndex: string;
  opacity: string;
  pointerEvents: string;
  display: string;
  visibility: string;
  width: number;
  height: number;
  top: number;
  left: number;
};

declare global {
  interface Window {
    __envPortalOverlays?: () => OverlaySnapshot[];
    __envPortalOverlayDebug?: {
      snapshots?: () => OverlaySnapshot[];
      cleanup?: () => void;
      sanitize?: () => number;
    };
  }
}

const isDevelopment = () => process.env.NODE_ENV !== 'production';

function selectorFor(element: Element): string {
  const id = element.id ? `#${element.id}` : '';
  const role = element.getAttribute('role');
  const overlay = element.getAttribute('data-envportal-overlay');
  const classes =
    element.className && typeof element.className === 'string'
      ? `.${element.className.split(/\s+/).filter(Boolean).slice(0, 4).join('.')}`
      : '';

  return `${element.tagName.toLowerCase()}${id}${overlay ? `[data-envportal-overlay="${overlay}"]` : ''}${role ? `[role="${role}"]` : ''}${classes}`;
}

function collectOverlays(): OverlaySnapshot[] {
  if (typeof window === 'undefined') {
    return [];
  }

  const viewportWidth = window.innerWidth;
  const viewportHeight = window.innerHeight;

  return Array.from(document.body.querySelectorAll<HTMLElement>('*'))
    .map((element) => {
      const style = window.getComputedStyle(element);
      const rect = element.getBoundingClientRect();
      const isFixedOrAbsolute = style.position === 'fixed' || style.position === 'absolute';
      const coversViewport =
        rect.width >= viewportWidth * 0.9 && rect.height >= viewportHeight * 0.9;
      const highStacking = Number.parseInt(style.zIndex || '0', 10) >= 20;
      const markedOverlay = element.hasAttribute('data-envportal-overlay');

      if (!markedOverlay && !(isFixedOrAbsolute && coversViewport && highStacking)) {
        return null;
      }

      return {
        selector: selectorFor(element),
        zIndex: style.zIndex,
        opacity: style.opacity,
        pointerEvents: style.pointerEvents,
        display: style.display,
        visibility: style.visibility,
        width: Math.round(rect.width),
        height: Math.round(rect.height),
        top: Math.round(rect.top),
        left: Math.round(rect.left),
      };
    })
    .filter((item): item is OverlaySnapshot => item !== null);
}

function warnAboutBlockingOverlays(overlays: OverlaySnapshot[]) {
  const suspicious = overlays.filter(isPointerEventsTrap);

  if (suspicious.length > 0) {
    // eslint-disable-next-line no-console
    console.warn(
      '[envportal-overlay-diagnostics] Invisible overlay may intercept pointer events',
      suspicious,
    );
  }
}

export function OverlayDiagnostics() {
  useEffect(() => {
    if (!isDevelopment()) {
      return undefined;
    }

    window.__envPortalOverlays = collectOverlays;
    window.__envPortalOverlayDebug = {
      ...(window.__envPortalOverlayDebug || {}),
      snapshots: collectOverlays,
    };
    const interval = window.setInterval(() => warnAboutBlockingOverlays(collectOverlays()), 3000);

    return () => {
      window.clearInterval(interval);
      delete window.__envPortalOverlays;
      if (window.__envPortalOverlayDebug) {
        delete window.__envPortalOverlayDebug.snapshots;
      }
    };
  }, []);

  return null;
}
