import { Skeleton } from './ui';

export function EnvironmentDetailsSkeleton() {
  return (
    <div className="space-y-4" aria-label="Loading environment details">
      <Skeleton className="h-24 w-full" />
      <Skeleton className="h-44 w-full" />
      <Skeleton className="h-36 w-full" />
    </div>
  );
}
