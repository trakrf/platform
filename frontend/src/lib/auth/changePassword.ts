import { isAxiosError } from 'axios';
import { authApi } from '@/lib/api/auth';
import { getServerErrorDetail } from '@/lib/api/errorMessage';
import { runPasswordChange } from '@/lib/api/client';
import { getTokenOrgId } from '@/lib/auth/orgContext';
import { invalidateAllOrgScopedData } from '@/lib/cache/orgScopedCache';
import { queryClient } from '@/lib/queryClient';
import { loadProfile, syncSession, useAuthStore } from '@/stores/authStore';

/** Change the signed-in user's password and carry on in the session it returns. */
export async function changePassword(currentPassword: string, newPassword: string): Promise<void> {
  let orgMoved = false;
  const userBefore = useAuthStore.getState().user?.id;
  const sameSession = () => {
    const { token, user } = useAuthStore.getState();
    return !!token && user?.id === userBefore;
  };

  await runPasswordChange(async () => {
    // This may have waited in the queue while another user signed in.
    syncSession();
    if (!sameSession()) throw new Error('You were logged out, so your password was not changed.');
    const orgBefore = getTokenOrgId();
    const { data } = await authApi.changePassword(currentPassword, newPassword).catch((err) => {
      // No answer from the app itself, only silence or a proxy's 5xx: it may have
      // changed the password.
      if (isAxiosError(err) && (!err.response || err.response.status >= 500) && !getServerErrorDetail(err)) {
        throw new Error(
          'No answer from the server, so your password may already be changed. Reload the page. If you are asked to log in, try the new password first.'
        );
      }
      throw err;
    });

    // Signed out, or another user signed in, while this was out: the new
    // session must not come back on this device.
    syncSession();
    if (!sameSession()) {
      await authApi.logout(data.refresh_token).catch(() => {});
      return;
    }

    // The forced-change gate reads the server-derived profile when it has one
    // and the persisted login user before that, so clear the flag on both.
    useAuthStore.setState((s) => ({
      token: data.access_token,
      refreshToken: data.refresh_token,
      // Only when set: a new profile object resets unsaved edits on the Profile screen.
      profile: s.profile?.must_change_password ? { ...s.profile, must_change_password: false } : s.profile,
      user: s.user?.must_change_password ? { ...s.user, must_change_password: false } : s.user,
    }));
    orgMoved = getTokenOrgId() !== orgBefore;
  });

  // The server moves a user who lost their org to one they still have.
  if (orgMoved) {
    try {
      await useAuthStore.getState().fetchProfile();
      // fetchProfile does not throw. A profile left on the old org would make
      // every save fail; with none, the token's org is used until it loads.
      const { profile, token } = useAuthStore.getState();
      if (token && (profile?.current_org?.id ?? null) !== getTokenOrgId()) {
        useAuthStore.setState({ profile: null });
        void loadProfile(token);
      }
      await invalidateAllOrgScopedData(queryClient);
    } catch (err) {
      // The password did change, so this must not read as a failed change.
      console.error('[changePassword] Failed to load the new org:', err);
    }
  }
}
