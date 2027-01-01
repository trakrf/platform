import '@testing-library/jest-dom';
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, cleanup, fireEvent } from '@testing-library/react';
import { ScanActionBar } from '../ScanActionBar';
import { useAuthStore } from '@/stores/authStore';
import { useOrgStore } from '@/stores/orgStore';

const noop = () => {};
const props = {
  showStart: true,
  showTriggerHint: false,
  readerState: 'Connected',
  currentPage: 1,
  totalPages: 30,
  totalItems: 300,
  onPrevious: noop,
  onNext: noop,
  onSave: noop,
  isSaveDisabled: true,
  isSaving: false,
  saveableCount: 0,
  saveTitle: '',
};

afterEach(() => {
  cleanup();
  useAuthStore.setState({ isAuthenticated: false } as never);
});

describe('ScanActionBar', () => {
  it('says how many rows match', () => {
    render(<ScanActionBar {...props} />);
    expect(screen.getByText('300 rows')).toBeInTheDocument();
  });

  it('says how many rows match when they fit on one page', () => {
    render(<ScanActionBar {...props} totalPages={1} totalItems={45} />);
    expect(screen.getByText('45 rows')).toBeInTheDocument();
  });

  it('opens the locked Save prompt upward, onto the screen', () => {
    useAuthStore.setState({ isAuthenticated: false } as never);
    useOrgStore.setState({ currentOrg: null } as never);
    render(<ScanActionBar {...props} />);
    fireEvent.click(screen.getByTestId('paid-gate-overlay'));
    expect(screen.getByRole('dialog')).toHaveClass('bottom-full');
  });
});
