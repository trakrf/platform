import { useQuery } from '@tanstack/react-query';
import { scanDevicesApi } from '@/lib/api/scandevices';

/** How often the open pane asks. Someone moving a tag is watching it. */
export const CANARY_POLL_MS = 5_000;

/** The canary tag state of each of a fixed reader's antennas. */
export function useReaderCanaries(deviceId: number) {
  const query = useQuery({
    queryKey: ['readerCanaries', deviceId],
    queryFn: async () => (await scanDevicesApi.getCanaries(deviceId)).data.data,
    refetchInterval: CANARY_POLL_MS,
  });
  return { canaries: query.data, error: query.error, fetchedAt: query.dataUpdatedAt };
}
