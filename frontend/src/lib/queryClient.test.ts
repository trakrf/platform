import { expect, it, vi } from 'vitest';
import { SESSION_CHANGED } from '@/lib/auth/tokenOrg';
import { queryClient } from './queryClient';

it.each([
  [SESSION_CHANGED, 1],
  ['Network Error', 2],
])('a query that failed with "%s" is tried %i time(s)', async (message, times) => {
  const queryFn = vi.fn().mockRejectedValue(new Error(message));
  await expect(
    queryClient.fetchQuery({ queryKey: [message], queryFn, retry: queryClient.getDefaultOptions().queries!.retry, retryDelay: 0 })
  ).rejects.toThrow(message);
  expect(queryFn).toHaveBeenCalledTimes(times);
});
