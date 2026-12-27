import { QueryClient } from '@tanstack/react-query';
import { SESSION_CHANGED } from '@/lib/auth/tokenOrg';

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 5 * 60 * 1000, // 5 minutes
      gcTime: 10 * 60 * 1000, // 10 minutes
      // Asking again after an org switch would store the new org's rows as the old one's.
      retry: (failures, error) => failures < 1 && error.message !== SESSION_CHANGED,
      refetchOnWindowFocus: false,
    },
  },
});
