import { zIndex } from './zIndex';

type DevelopmentModeBannerProps = {
  visible: boolean;
};

export function isDevelopmentModeBannerEnabled(): boolean {
  return process.env.NEXT_PUBLIC_ENABLE_DEV_MODE_BANNER === 'true';
}

export function DevelopmentModeBanner({ visible }: DevelopmentModeBannerProps) {
  if (!visible || !isDevelopmentModeBannerEnabled()) {
    return null;
  }

  return (
    <div
      className="fixed inset-x-0 top-0 border-b border-orange-500/70 bg-orange-950 px-4 py-2 text-orange-50 shadow-lg shadow-black/30"
      style={{ zIndex: zIndex.banner }}
    >
      <div className="mx-auto flex max-w-6xl flex-col gap-1 text-sm sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-2 font-semibold">
          <span className="rounded border border-orange-300/70 bg-orange-900 px-2 py-0.5 text-xs uppercase tracking-[0.18em]">
            Development Mode
          </span>
          <span>Authentication Disabled</span>
        </div>
        <p className="text-xs text-orange-100">
          This gateway is running without production authentication. Do not use this mode for shared
          or production access.
        </p>
      </div>
    </div>
  );
}
