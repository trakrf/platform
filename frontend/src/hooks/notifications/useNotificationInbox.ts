import { useMutation, useQuery, useQueryClient, type QueryKey } from '@tanstack/react-query';
import { useOrgStore } from '@/stores/orgStore';
import { notificationsApi } from '@/lib/api/notifications';
import { ensureOrgContext } from '@/lib/auth/orgContext';
import { sameUserAndOrg } from '@/lib/auth/tokenOrg';
import { useAuthStore } from '@/stores/authStore';
import type { InboxItem, ListInboxResponse } from '@/types/notifications';

const INBOX_KEY = 'notificationInbox';

/** How often the inbox refetches while no live stream is carrying changes. */
export const INBOX_POLL_MS = 15_000;

export interface UseNotificationInboxOptions {
  /** True while the inbox stream is connected; polling stops then. */
  live: boolean;
  page?: number;
  perPage?: number;
}

export interface UseNotificationInboxResult {
  items: InboxItem[];
  unreadCount: number;
  total: number;
  isLoading: boolean;
  isFetching: boolean;
  error: unknown;
  refetch: () => void;
}

/**
 * The signed-in member's inbox from GET /notification-inbox, newest first.
 * Every page shares the ['notificationInbox', orgId] prefix, so the stream
 * and the mutations below can reach all of them at once.
 */
export function useNotificationInbox({
  live,
  page = 1,
  perPage = 5,
}: UseNotificationInboxOptions): UseNotificationInboxResult {
  const orgId = useOrgStore((state) => state.currentOrg?.id);

  const result = useQuery({
    queryKey: [INBOX_KEY, orgId, { page, per_page: perPage }],
    queryFn: async () => {
      const response = await notificationsApi.listInbox({
        page,
        per_page: perPage,
      });
      return response.data;
    },
    enabled: orgId !== undefined,
    refetchInterval: live ? false : INBOX_POLL_MS,
    // Keep the previous page while the next loads, but never across an org
    // switch, or the last org's inbox would show until the new one arrives.
    placeholderData: (prev, prevQuery) => (prevQuery?.queryKey[1] === orgId ? prev : undefined),
  });

  return {
    items: result.data?.data ?? [],
    unreadCount: result.data?.unread_count ?? 0,
    total: result.data?.pagination.total ?? 0,
    isLoading: result.isLoading,
    isFetching: result.isFetching,
    error: result.error,
    refetch: result.refetch,
  };
}

type Snapshot = [QueryKey, ListInboxResponse | undefined][];

/** What a pending mutation restores on failure, and for whom it was taken. */
interface Context {
  snapshot: Snapshot;
  token: string | null;
}

/** Whether `token` is still for the signed-in user and org. */
function sameSession(token: string | null): boolean {
  const now = useAuthStore.getState().token;
  return token === now || (!!token && !!now && sameUserAndOrg(token, now));
}

/** Marks one or all entries viewed, optimistically in every cached page. */
export function useInboxMutations() {
  const queryClient = useQueryClient();
  const orgId = useOrgStore((state) => state.currentOrg?.id);
  const prefix = [INBOX_KEY, orgId];

  // Applies `update` to every cached page and returns what they held before.
  const optimistic = async (
    update: (page: ListInboxResponse, viewedAt: string) => ListInboxResponse,
  ): Promise<Context> => {
    const token = useAuthStore.getState().token;
    await queryClient.cancelQueries({ queryKey: prefix });
    const snapshot = queryClient.getQueriesData<ListInboxResponse>({
      queryKey: prefix,
    });
    const viewedAt = new Date().toISOString();
    queryClient.setQueriesData<ListInboxResponse>({ queryKey: prefix }, (page) =>
      page ? update(page, viewedAt) : page,
    );
    return { snapshot, token };
  };

  // The key holds only the org, so a snapshot taken for one member must not be
  // written back once another has signed in: it would show them these alerts.
  const restore = (context: Context | undefined) => {
    if (!context || !sameSession(context.token)) return;
    for (const [key, data] of context?.snapshot ?? []) queryClient.setQueryData(key, data);
  };

  const settle = () => queryClient.invalidateQueries({ queryKey: prefix });

  const viewOne = useMutation({
    mutationFn: async (id: number) => {
      await ensureOrgContext();
      await notificationsApi.viewInboxItem(id);
    },
    onMutate: (id: number) => {
      // unread_count is the member's total, the same on every page, so it
      // drops everywhere when any cached page shows the entry unread.
      const wasUnread = queryClient
        .getQueriesData<ListInboxResponse>({ queryKey: prefix })
        .some(([, page]) => page?.data.some((item) => item.id === id && item.viewed_at === null));
      return optimistic((page, viewedAt) => ({
        ...page,
        data: page.data.map((item) =>
          item.id === id && item.viewed_at === null ? { ...item, viewed_at: viewedAt } : item,
        ),
        unread_count: wasUnread ? Math.max(0, page.unread_count - 1) : page.unread_count,
      }));
    },
    onError: (_err, _id, context) => restore(context),
    onSettled: settle,
  });

  const viewAll = useMutation({
    mutationFn: async () => {
      await ensureOrgContext();
      await notificationsApi.viewAllInbox();
    },
    onMutate: () =>
      optimistic((page, viewedAt) => ({
        ...page,
        data: page.data.map((item) =>
          item.viewed_at === null ? { ...item, viewed_at: viewedAt } : item,
        ),
        unread_count: 0,
      })),
    onError: (_err, _vars, context) => restore(context),
    onSettled: settle,
  });

  return {
    markViewed: viewOne.mutateAsync,
    markAllViewed: () => viewAll.mutateAsync(),
    isMarkingViewed: viewOne.isPending,
    isMarkingAllViewed: viewAll.isPending,
  };
}
