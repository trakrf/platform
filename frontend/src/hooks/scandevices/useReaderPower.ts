import { useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { scanDevicesApi } from '@/lib/api/scandevices';
import { ensureOrgContext } from '@/lib/auth/orgContext';
import type { ReaderPowerAction } from '@/types/scandevices';

/**
 * Cleanly reboot or power off a fixed reader. `sent` is the action the reader
 * last acknowledged, cleared when another is sent; the reader then goes offline,
 * so there is nothing to poll.
 */
export function useReaderPower(deviceId: number) {
  const [sent, setSent] = useState<ReaderPowerAction | null>(null);
  const mutation = useMutation({
    mutationFn: async (action: ReaderPowerAction) => {
      await ensureOrgContext();
      return (await scanDevicesApi.readerPower(deviceId, action)).data.data;
    },
    onMutate: () => setSent(null),
    onSuccess: (res) => setSent(res.action),
  });
  return {
    power: async (action: ReaderPowerAction) => {
      await mutation.mutateAsync(action).catch(() => undefined);
    },
    isPending: mutation.isPending,
    error: mutation.error as unknown,
    sent,
  };
}
