import '@testing-library/jest-dom';
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest';
import { render, screen, cleanup, fireEvent } from '@testing-library/react';
import { ReaderPowerPanel } from './ReaderPowerPanel';
import { useReaderPower, useReaderSoftware } from '@/hooks/scandevices';
import type { ReaderSoftware } from '@/types/scandevices';

vi.mock('@/hooks/scandevices');

const power = vi.fn(() => Promise.resolve());

const both: ReaderSoftware = {
  daemon: { version: 'v1' },
  supports_update: true,
  supports_reboot: true,
  supports_shutdown: true,
};

function setup(
  software: ReaderSoftware | undefined,
  over: Partial<ReturnType<typeof useReaderPower>> = {}
) {
  vi.mocked(useReaderSoftware).mockReturnValue({ software } as ReturnType<
    typeof useReaderSoftware
  >);
  vi.mocked(useReaderPower).mockReturnValue({
    power,
    isPending: false,
    error: null,
    sent: null,
    ...over,
  });
  return render(<ReaderPowerPanel deviceId={10} />);
}

describe('ReaderPowerPanel', () => {
  beforeEach(() => power.mockClear());
  afterEach(() => cleanup());

  it('renders nothing for a reader that supports neither action', () => {
    const { container } = setup({ ...both, supports_reboot: false, supports_shutdown: false });
    expect(container).toBeEmptyDOMElement();
  });

  it('reboots only after confirmation', () => {
    setup(both);
    fireEvent.click(screen.getByRole('button', { name: /^reboot$/i }));
    expect(power).not.toHaveBeenCalled();
    expect(screen.getByRole('dialog')).toHaveTextContent(/reconnects on its own/i);
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    expect(power).toHaveBeenCalledWith('reboot');
  });

  it('warns that a shutdown needs someone on site, then shuts down', () => {
    setup(both);
    fireEvent.click(screen.getByRole('button', { name: /^shut down$/i }));
    expect(screen.getByRole('dialog')).toHaveTextContent(/someone on site/i);
    fireEvent.click(screen.getByTestId('modal-confirm-button'));
    expect(power).toHaveBeenCalledWith('shutdown');
  });

  it('cancel sends nothing', () => {
    setup(both);
    fireEvent.click(screen.getByRole('button', { name: /^shut down$/i }));
    fireEvent.click(screen.getByTestId('modal-cancel-button'));
    expect(power).not.toHaveBeenCalled();
  });

  it('offers only what the reader supports', () => {
    setup({ ...both, supports_shutdown: false });
    expect(screen.getByRole('button', { name: /^reboot$/i })).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /^shut down$/i })).not.toBeInTheDocument();
  });

  it("shows the reader's refusal reason", () => {
    setup(both, {
      error: { response: { status: 409, data: { error: { detail: 'already going down: reboot' } } } },
    });
    expect(screen.getByText(/the reader refused: already going down: reboot/i)).toBeInTheDocument();
  });

  it('says what happens next once a shutdown is accepted, and stays usable', () => {
    setup(both, { sent: 'shutdown' });
    expect(screen.getByText(/shutting down/i)).toHaveTextContent(/power-cycle it on site/i);
    expect(screen.getByRole('button', { name: /^reboot$/i })).toBeEnabled();
  });

  it('does not blame the network for an unpaid org', () => {
    setup(both, { error: { response: { status: 402 } } });
    expect(screen.getByText(/needs an active subscription/i)).toBeInTheDocument();
  });

  it("shows the server's reason for other client errors", () => {
    setup(both, {
      error: { response: { status: 404, data: { error: { detail: 'scan device not found' } } } },
    });
    expect(screen.getByText('scan device not found')).toBeInTheDocument();
  });
});
