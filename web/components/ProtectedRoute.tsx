import type { ReactNode } from 'react';
import { useEffect } from 'react';
import { useRouter } from 'next/router';
import { useAuth } from '../lib/auth';

type ProtectedRouteProps = {
  children: ReactNode;
};

export function ProtectedRoute({ children }: ProtectedRouteProps) {
  const { isAuthenticated, isLoading, status } = useAuth();
  const router = useRouter();

  useEffect(() => {
    if (!isLoading && !isAuthenticated && status !== 'loading') {
      void router.replace('/login');
    }
  }, [isAuthenticated, isLoading, router, status]);

  if (isLoading) {
    return <p>Checking session…</p>;
  }

  if (!isAuthenticated) {
    return <p>Redirecting to login…</p>;
  }

  return <>{children}</>;
}
