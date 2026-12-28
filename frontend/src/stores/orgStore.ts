import { create } from 'zustand';
import { createStoreWithTracking } from './createStore';
import { orgsApi } from '@/lib/api/orgs';
import { setOrgToken } from '@/lib/auth/orgContext';
import { useAuthStore } from './authStore';
import type { UserOrgWithRole, UserOrg, OrgRole, Organization } from '@/types/org';

interface OrgState {
  // Derived state (computed from authStore.profile)
  currentOrg: UserOrgWithRole | null;
  currentRole: OrgRole | null;
  orgs: UserOrg[];

  // Action state
  isLoading: boolean;
  error: string | null;

  // Actions
  switchOrg: (orgId: number) => Promise<void>;
  createOrg: (name: string) => Promise<Organization>;
  clearError: () => void;
  syncFromProfile: () => void;
}

export const useOrgStore = create<OrgState>()(
  createStoreWithTracking(
    (set) => ({
      // Initial state
      currentOrg: null,
      currentRole: null,
      orgs: [],
      isLoading: false,
      error: null,

      // Sync state from authStore profile
      // Note: Central invalidation is now called by authStore after login/logout
      syncFromProfile: () => {
        const profile = useAuthStore.getState().profile;

        if (profile) {
          set({
            currentOrg: profile.current_org,
            currentRole: profile.current_org?.role ?? null,
            orgs: profile.orgs,
          });
        } else {
          set({
            currentOrg: null,
            currentRole: null,
            orgs: [],
          });
        }
      },

      // Switch to a different organization
      switchOrg: async (orgId: number) => {
        set({ isLoading: true, error: null });
        try {
          await setOrgToken(orgId);

          // Call central invalidation
          const { invalidateAllOrgScopedData } = await import('@/lib/cache/orgScopedCache');
          const { queryClient } = await import('@/lib/queryClient');
          await invalidateAllOrgScopedData(queryClient);

          // Refetch profile to get updated current_org
          await useAuthStore.getState().fetchProfile();

          // Sync derived state
          const profile = useAuthStore.getState().profile;
          if (profile) {
            set({
              currentOrg: profile.current_org,
              currentRole: profile.current_org?.role ?? null,
              orgs: profile.orgs,
            });
          }
        } catch (err: unknown) {
          const axiosError = err as { response?: { data?: { detail?: string; error?: string } }; message?: string };
          const errorMessage =
            axiosError.response?.data?.detail ||
            axiosError.response?.data?.error ||
            axiosError.message ||
            'Failed to switch organization';
          set({ error: errorMessage });
          throw err;
        } finally {
          set({ isLoading: false });
        }
      },

      // Create a new organization
      createOrg: async (name: string) => {
        set({ isLoading: true, error: null });
        try {
          const response = await orgsApi.create({ name });
          const newOrg = response.data.data;
          // Refetch profile to get updated orgs list
          await useAuthStore.getState().fetchProfile();
          // Sync derived state
          const profile = useAuthStore.getState().profile;
          if (profile) {
            set({
              currentOrg: profile.current_org,
              currentRole: profile.current_org?.role ?? null,
              orgs: profile.orgs,
            });
          }
          return newOrg;
        } catch (err: unknown) {
          const axiosError = err as { response?: { data?: { detail?: string; error?: string } }; message?: string };
          const errorMessage =
            axiosError.response?.data?.detail ||
            axiosError.response?.data?.error ||
            axiosError.message ||
            'Failed to create organization';
          set({ error: errorMessage });
          throw err;
        } finally {
          set({ isLoading: false });
        }
      },

      clearError: () => set({ error: null }),
    }),
    'orgStore'
  )
);

// Subscribe to authStore profile changes and sync
useAuthStore.subscribe((state, prevState) => {
  if (state.profile !== prevState.profile) {
    useOrgStore.getState().syncFromProfile();
  }
});
