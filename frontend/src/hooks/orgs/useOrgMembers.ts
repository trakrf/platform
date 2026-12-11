import { useQuery } from '@tanstack/react-query';
import { orgsApi } from '@/lib/api/orgs';
import { useOrgStore } from '@/stores/orgStore';

/**
 * Fetch the current org's members. Always refetched on mount: the members
 * screen changes them without going through this cache.
 */
export function useOrgMembers() {
  const orgId = useOrgStore((state) => state.currentOrg?.id);

  const query = useQuery({
    queryKey: ['orgMembers', orgId],
    queryFn: async () => {
      const response = await orgsApi.listMembers(orgId as number);
      return response.data.data ?? [];
    },
    enabled: orgId != null,
    staleTime: 0,
  });

  return { members: query.data ?? [], isLoading: query.isLoading, error: query.error };
}
