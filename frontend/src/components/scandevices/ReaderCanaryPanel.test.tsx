import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import { ReaderCanaryPanel, formatAgo } from './ReaderCanaryPanel';
import { useReaderCanaries } from '@/hooks/scandevices';
import type { AntennaCanary, ReaderCanaries } from '@/types/scandevices';

vi.mock('@/hooks/scandevices');

const NOW = Date.parse('2027-01-02T12:00:00Z');
const ago = (s: number) => new Date(NOW - s * 1000).toISOString();
const sighting = (s: number, name = 'Dock', rssi?: number) => ({
  tag_id: name.length, location_id: 1, location_name: name, last_seen_at: ago(s), rssi,
});
const antenna = (over: Partial<AntennaCanary>): AntennaCanary => ({
  scan_point_id: 1, antenna_port: 1, state: 'none', mismatches: [], ...over,
});

function show(over: Partial<ReaderCanaries>, error: unknown = null) {
  vi.mocked(useReaderCanaries).mockReturnValue({
    canaries: { all_silent: false, antennas: [], ...over }, error, fetchedAt: NOW,
  } as ReturnType<typeof useReaderCanaries>);
  return render(<ReaderCanaryPanel deviceId={10} />);
}

describe('ReaderCanaryPanel', () => {
  afterEach(() => cleanup());

  it('shows when a live canary was last seen, and how strongly', () => {
    show({ antennas: [antenna({ state: 'live', canary: sighting(2, 'Dock', -52) })] });
    expect(screen.getByText(/Canary: last seen 2 s ago, -52 dBm/)).toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('leaves the signal out when the reader sent none', () => {
    show({ antennas: [antenna({ state: 'live', canary: sighting(2) })] });
    expect(screen.queryByText(/dBm/)).not.toBeInTheDocument();
  });

  it('turns a silent antenna red and says so in words', () => {
    show({ antennas: [antenna({ state: 'silent', canary: sighting(600) })] });
    expect(screen.getByText(/Canary silent: last seen 10 min ago/)).toBeInTheDocument();
    expect(screen.getByRole('listitem').className).toContain('bg-red-50');
  });

  it('says there is no canary', () => {
    show({ antennas: [antenna({})] });
    expect(screen.getByText(/No canary/)).toBeInTheDocument();
  });

  it('warns when another location’s tag is read', () => {
    show({ antennas: [antenna({ mismatches: [sighting(3, 'Yard')] })] });
    expect(screen.getByText(/Reads the tag of Yard/)).toBeInTheDocument();
  });

  it('tells halted reads from a silent reader when every canary stops', () => {
    const antennas = [antenna({ state: 'silent', canary: sighting(600) })];
    show({ all_silent: true, antennas });
    expect(screen.getByRole('alert')).toHaveTextContent(/Every canary has stopped/);
    cleanup();
    show({
      all_silent: true, reader_silent_since: ago(500),
      antennas: [antenna({ state: 'unknown', canary: sighting(600) })],
    });
    expect(screen.getByRole('alert')).toHaveTextContent(/Nothing is arriving from this reader/);
  });

  it('does not show old state as current when loading fails', () => {
    show({ antennas: [antenna({ state: 'live', canary: sighting(2) })] }, new Error('500'));
    expect(screen.getByText(/Could not load canary/)).toBeInTheDocument();
    expect(screen.queryByText(/last seen/)).not.toBeInTheDocument();
  });
});

describe('formatAgo', () => {
  it.each([[-3, '0 s ago'], [59, '59 s ago'], [60, '1 min ago'], [7200, '2 h ago'], [172800, '2 d ago']])(
    '%i s', (s, want) => expect(formatAgo(ago(s), NOW)).toBe(want)
  );
});
