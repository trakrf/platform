import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useLocationStore } from '@/stores/locations/locationStore';
import { locationsApi } from '@/lib/api/locations';
import { ensureOrgContext } from '@/lib/auth/orgContext';
import type {
  Location,
  CreateLocationRequest,
  UpdateLocationRequest,
} from '@/types/locations';

/** Normalize raw public API location to internal shape. Resolves parent_id from store cache. */
function normalizeLocation(raw: Location): Location {
  const byExternalKey = useLocationStore.getState().cache?.byExternalKey;
  const parentId = raw.parent_external_key
    ? (byExternalKey?.get(raw.parent_external_key)?.id ?? null)
    : null;
  return {
    ...raw,
    parent_id: parentId,
  };
}

export function useLocationMutations() {
  const queryClient = useQueryClient();

  const createMutation = useMutation({
    mutationFn: async (data: CreateLocationRequest) => {
      await ensureOrgContext();
      const response = await locationsApi.create(data);
      return normalizeLocation(response.data.data);
    },
    onSuccess: (location) => {
      useLocationStore.getState().addLocation(location);
      queryClient.invalidateQueries({ queryKey: ['locations'] });
    },
  });

  const updateMutation = useMutation({
    mutationFn: async ({
      id,
      updates,
    }: {
      id: number;
      updates: UpdateLocationRequest;
    }) => {
      await ensureOrgContext();
      const response = await locationsApi.update(id, updates);
      return normalizeLocation(response.data.data);
    },
    onSuccess: (location) => {
      useLocationStore.getState().updateLocation(location.id, location);
      queryClient.invalidateQueries({ queryKey: ['locations'] });
      queryClient.invalidateQueries({ queryKey: ['location', location.id] });
    },
  });

  const deleteMutation = useMutation({
    mutationFn: async (id: number) => {
      await ensureOrgContext();
      try {
        await locationsApi.delete(id);
      } catch (err) {
        // 404 means the location is already gone — typically an earlier delete
        // that finished on the server after its response was lost. The outcome
        // the caller asked for holds, so treat it as success.
        if ((err as { response?: { status?: number } })?.response?.status !== 404) throw err;
      }
      return id;
    },
    onSuccess: (id) => {
      useLocationStore.getState().deleteLocation(id);
      queryClient.invalidateQueries({ queryKey: ['locations'] });
      queryClient.invalidateQueries({ queryKey: ['location', id] });
    },
  });

  return {
    create: createMutation.mutateAsync,
    update: updateMutation.mutateAsync,
    delete: deleteMutation.mutateAsync,
    isCreating: createMutation.isPending,
    isUpdating: updateMutation.isPending,
    isDeleting: deleteMutation.isPending,
    createError: createMutation.error,
    updateError: updateMutation.error,
    deleteError: deleteMutation.error,
  };
}
