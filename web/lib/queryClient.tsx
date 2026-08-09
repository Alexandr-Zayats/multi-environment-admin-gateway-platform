import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useMemo, type ReactNode } from 'react';
import { isApiError, isUnauthorizedStatus } from './api';

type QueryClientProviderProps = {
  children: ReactNode;
};

export function AppQueryProvider({ children }: QueryClientProviderProps) {
  const queryClient = useMemo(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: {
            refetchOnWindowFocus: false,
            retry: (failureCount, error) => {
              if (isApiError(error) && isUnauthorizedStatus(error.status)) {
                return false;
              }
              return failureCount < 1;
            },
            staleTime: 1000 * 5,
          },
          mutations: {
            retry: (failureCount, error) => {
              if (isApiError(error) && isUnauthorizedStatus(error.status)) {
                return false;
              }
              return failureCount < 1;
            },
          },
        },
      }),
    [],
  );

  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}
