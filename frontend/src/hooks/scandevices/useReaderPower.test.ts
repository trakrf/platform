import { describe, it, expect, vi } from 'vitest';
import { createElement, type ReactNode } from 'react';
import { renderHook, waitFor, act } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { useReaderPower } from './useReaderPower';
import { scanDevicesApi } from '@/lib/api/scandevices';

vi.mock('@/lib/auth/orgContext', () => ({
  ensureOrgContext: vi.fn(() => Promise.resolve()),
}));
vi.mock('@/lib/api/scandevices', () => ({
  scanDevicesApi: { readerPower: vi.fn() },
}));

function wrapper() {
  const qc = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  });
  return function Wrapper({ children }: { children: ReactNode }) {
    return createElement(QueryClientProvider, { client: qc }, children);
  };
}

describe('useReaderPower', () => {
  it('posts the action and records it as sent once the reader acknowledges', async () => {
    vi.mocked(scanDevicesApi.readerPower).mockResolvedValue({
      data: { data: { action: 'reboot', in_ms: 2000 } },
    } as Awaited<ReturnType<typeof scanDevicesApi.readerPower>>);
    const { result } = renderHook(() => useReaderPower(10), {
      wrapper: wrapper(),
    });
    expect(result.current.sent).toBeNull();
    await act(() => result.current.power('reboot'));
    expect(scanDevicesApi.readerPower).toHaveBeenCalledWith(10, 'reboot');
    await waitFor(() => expect(result.current.sent).toBe('reboot'));
  });

  it('clears the last acknowledgement when another action is sent', async () => {
    vi.mocked(scanDevicesApi.readerPower)
      .mockResolvedValueOnce({
        data: { data: { action: 'reboot', in_ms: 2000 } },
      } as Awaited<ReturnType<typeof scanDevicesApi.readerPower>>)
      .mockRejectedValueOnce({ response: { status: 409 } });
    const { result } = renderHook(() => useReaderPower(10), {
      wrapper: wrapper(),
    });
    await act(() => result.current.power('reboot'));
    await waitFor(() => expect(result.current.sent).toBe('reboot'));
    await act(() => result.current.power('reboot'));
    await waitFor(() => expect(result.current.error).toBeTruthy());
    expect(result.current.sent).toBeNull();
  });

  it('leaves nothing marked sent when the reader refuses', async () => {
    vi.mocked(scanDevicesApi.readerPower).mockRejectedValue({
      response: { status: 409 },
    });
    const { result } = renderHook(() => useReaderPower(10), {
      wrapper: wrapper(),
    });
    await act(() => result.current.power('shutdown'));
    await waitFor(() => expect(result.current.error).toBeTruthy());
    expect(result.current.sent).toBeNull();
  });
});
