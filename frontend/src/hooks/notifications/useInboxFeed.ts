// useInboxFeed — owns the in-app inbox stream while mounted.
//
// Each frame is only a hint that the inbox changed, so the hook refetches the
// inbox queries rather than reading the payload. Keyed on the token's org, which
// is what the server scopes the stream by: a new org means a new scope, so the
// old stream must close and a fresh one open. The profile's org can differ from
// it for a while (an org switched on another device), so it is not the key.
// `live` tells the inbox query to stop polling.
//
// After an eviction (another window of this member took the slot) a hidden
// window stays closed until it is visible again, so windows do not keep
// evicting each other; meanwhile the query falls back to polling. A window
// evicted while visible retries after one poll interval, taking the slot back
// from whichever window is oldest, most likely a hidden one.

import { useEffect, useState } from 'react';
import { useQueryClient, type QueryFilters } from '@tanstack/react-query';
import { openInboxStream } from '@/lib/api/notifications/inboxStream';
import { API_BASE_URL, refreshSession } from '@/lib/api/client';
import { useAuthStore } from '@/stores/authStore';
import { INBOX_POLL_MS } from '@/hooks/notifications/useNotificationInbox';
import { orgIdOf } from '@/lib/auth/tokenOrg';

const INBOX: QueryFilters = { queryKey: ['notificationInbox'] };

// An inbox query loading for the first time. Invalidating one joins the request
// in flight rather than restarting it (query-core only cancels a fetch that
// already has data), and that request may have read the inbox before the hint.
const FIRST_LOAD: QueryFilters = {
  ...INBOX,
  predicate: (query) => query.state.data === undefined && query.state.fetchStatus === 'fetching',
};

export function useInboxFeed({ enabled }: { enabled: boolean }): {
  live: boolean;
} {
  const queryClient = useQueryClient();
  const tokenOrgId = useAuthStore((s) => (s.token ? orgIdOf(s.token) : null));
  const [live, setLive] = useState(false);
  const [reopenTick, setReopenTick] = useState(0);

  useEffect(() => {
    if (!enabled || tokenOrgId === null) {
      setLive(false);
      return;
    }

    const refetch = async () => {
      if (queryClient.isFetching(FIRST_LOAD) > 0) await queryClient.cancelQueries(FIRST_LOAD);
      await queryClient.invalidateQueries(INBOX);
    };
    let onVisible: (() => void) | null = null;
    let retry: ReturnType<typeof setTimeout> | null = null;
    const stopWaiting = () => {
      if (onVisible) document.removeEventListener('visibilitychange', onVisible);
      onVisible = null;
      if (retry !== null) clearTimeout(retry);
      retry = null;
    };
    const reopen = () => {
      stopWaiting();
      setReopenTick((n) => n + 1);
    };

    const handle = openInboxStream({
      baseURL: API_BASE_URL,
      getToken: () => useAuthStore.getState().token,
      onUnauthorized: async () => {
        try {
          return await refreshSession();
        } catch {
          return false;
        }
      },
      onOpen: () => {
        setLive(true);
        // Catch up on anything sent while the stream was down.
        void refetch();
      },
      onEvents: () => void refetch(),
      onDown: () => setLive(false),
      onEvicted: () => {
        setLive(false);
        stopWaiting();
        onVisible = () => {
          if (document.visibilityState === 'visible') {
            reopen();
          } else if (retry !== null) {
            // Hidden now: wait to be shown rather than retake the slot.
            clearTimeout(retry);
            retry = null;
          }
        };
        document.addEventListener('visibilitychange', onVisible);
        if (document.visibilityState === 'visible') retry = setTimeout(reopen, INBOX_POLL_MS);
      },
    });

    return () => {
      handle.close();
      stopWaiting();
      setLive(false);
    };
  }, [tokenOrgId, reopenTick, enabled, queryClient]);

  return { live };
}
