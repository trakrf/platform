// useInboxFeed — owns the in-app inbox stream while mounted.
//
// Each frame is only a hint that the inbox changed, so the hook refetches the
// inbox queries rather than reading the payload. Keyed on the active org: a
// switch mints a new token and a new server-side scope, so the old stream must
// close and a fresh one open. `live` tells the inbox query to stop polling.
//
// After an eviction (another window of this member took the slot) a hidden
// window stays closed until it is visible again, so windows do not keep
// evicting each other; meanwhile the query falls back to polling. A window
// evicted while visible retries after one poll interval, taking the slot back
// from whichever window is oldest, most likely a hidden one.

import { useEffect, useState } from 'react';
import { useQueryClient } from '@tanstack/react-query';
import { openInboxStream } from '@/lib/api/notifications/inboxStream';
import { API_BASE_URL, refreshSession } from '@/lib/api/client';
import { useAuthStore } from '@/stores/authStore';
import { INBOX_POLL_MS } from '@/hooks/notifications/useNotificationInbox';
import { useOrgStore } from '@/stores/orgStore';

export function useInboxFeed({ enabled }: { enabled: boolean }): {
  live: boolean;
} {
  const queryClient = useQueryClient();
  const activeOrgId = useOrgStore((s) => s.currentOrg?.id);
  const [live, setLive] = useState(false);
  const [reopenTick, setReopenTick] = useState(0);

  useEffect(() => {
    if (!enabled || activeOrgId === undefined) {
      setLive(false);
      return;
    }

    const refetch = () => queryClient.invalidateQueries({ queryKey: ['notificationInbox'] });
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
  }, [activeOrgId, reopenTick, enabled, queryClient]);

  return { live };
}
