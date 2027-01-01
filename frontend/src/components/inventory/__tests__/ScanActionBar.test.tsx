import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, cleanup } from '@testing-library/react';
import { ScanActionBar } from '../ScanActionBar';

const noop = () => {};
const props = {
  showStart: true,
  showTriggerHint: false,
  readerState: 'Connected',
  currentPage: 1,
  totalPages: 1,
  totalItems: 5,
  onPrevious: noop,
  onNext: noop,
  onSave: noop,
  isSaveDisabled: true,
  isSaving: false,
  saveableCount: 0,
  saveTitle: '',
};

afterEach(() => cleanup());

describe('ScanActionBar', () => {
  it('hides the pager when everything fits on one page', () => {
    render(<ScanActionBar {...props} />);
    expect(screen.queryByLabelText('Previous page')).not.toBeInTheDocument();
  });

  it('keeps the pager when the list shrank under the current page, so the user can get back', () => {
    const onPrevious = vi.fn();
    render(<ScanActionBar {...props} currentPage={2} totalPages={1} onPrevious={onPrevious} />);
    const previous = screen.getByLabelText('Previous page');
    expect(previous).toBeEnabled();
    previous.click();
    expect(onPrevious).toHaveBeenCalled();
  });
});
