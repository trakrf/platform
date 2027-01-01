import '@testing-library/jest-dom';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent, cleanup } from '@testing-library/react';
import { InventorySettingsPanel } from '../InventorySettingsPanel';

afterEach(cleanup);

function defaultProps(overrides: Partial<React.ComponentProps<typeof InventorySettingsPanel>> = {}) {
  return {
    isOpen: true,
    onToggle: vi.fn(),
    rfPower: 30,
    onRfPowerChange: vi.fn(),
    showLeadingZeros: false,
    onShowLeadingZerosChange: vi.fn(),
    autoClearOnSave: false,
    onAutoClearOnSaveChange: vi.fn(),
    ...overrides,
  };
}

describe('InventorySettingsPanel auto-clear toggle', () => {
  it('renders the Auto-clear after Save checkbox unchecked by default', () => {
    render(<InventorySettingsPanel {...defaultProps()} />);

    const checkbox = screen.getByRole('checkbox', { name: /auto-clear after save/i });
    expect(checkbox).toBeInTheDocument();
    expect(checkbox).not.toBeChecked();
  });

  it('reflects autoClearOnSave=true as checked', () => {
    render(<InventorySettingsPanel {...defaultProps({ autoClearOnSave: true })} />);

    const checkbox = screen.getByRole('checkbox', { name: /auto-clear after save/i });
    expect(checkbox).toBeChecked();
  });

  it('invokes onAutoClearOnSaveChange when toggled', () => {
    const onAutoClearOnSaveChange = vi.fn();
    render(
      <InventorySettingsPanel {...defaultProps({ onAutoClearOnSaveChange })} />
    );

    fireEvent.click(screen.getByRole('checkbox', { name: /auto-clear after save/i }));

    expect(onAutoClearOnSaveChange).toHaveBeenCalledWith(true);
  });

  it('hides the toggle when the panel is closed', () => {
    render(<InventorySettingsPanel {...defaultProps({ isOpen: false })} />);

    expect(
      screen.queryByRole('checkbox', { name: /auto-clear after save/i })
    ).not.toBeInTheDocument();
  });
});

describe('InventorySettingsPanel keyboard focus', () => {
  it('moves focus into the panel when it opens, and back where it came from when it closes', () => {
    const opener = document.createElement('button');
    document.body.appendChild(opener);
    opener.focus();

    const { rerender } = render(<InventorySettingsPanel {...defaultProps({ isOpen: false })} />);
    rerender(<InventorySettingsPanel {...defaultProps({ isOpen: true })} />);
    expect(screen.getByRole('button', { name: 'Close settings' })).toHaveFocus();

    rerender(<InventorySettingsPanel {...defaultProps({ isOpen: false })} />);
    expect(opener).toHaveFocus();
    opener.remove();
  });

  it('closes on Escape', () => {
    const onToggle = vi.fn();
    render(<InventorySettingsPanel {...defaultProps({ onToggle })} />);
    fireEvent.keyDown(screen.getByRole('button', { name: 'Close settings' }), { key: 'Escape' });
    expect(onToggle).toHaveBeenCalled();
  });
});

describe('InventorySettingsPanel return focus', () => {
  it('returns focus to the button that opened it, even when the element focused at opening is gone', () => {
    const menuButton = document.createElement('button');
    const menuItem = document.createElement('button');
    document.body.append(menuButton, menuItem);
    menuItem.focus();

    const { rerender } = render(<InventorySettingsPanel {...defaultProps({ isOpen: true, returnFocusTo: menuButton })} />);
    menuItem.remove(); // the menu closed and took its item with it
    rerender(<InventorySettingsPanel {...defaultProps({ isOpen: false, returnFocusTo: menuButton })} />);
    expect(menuButton).toHaveFocus();
    menuButton.remove();
  });
});

describe('InventorySettingsPanel outside tap', () => {
  it('closes on a tap outside it, and leaves focus where the tap went', () => {
    const opener = document.createElement('button');
    const elsewhere = document.createElement('input');
    document.body.append(opener, elsewhere);
    const onToggle = vi.fn();
    const { rerender } = render(<InventorySettingsPanel {...defaultProps({ onToggle, returnFocusTo: opener })} />);

    fireEvent.pointerDown(elsewhere);
    expect(onToggle).toHaveBeenCalledTimes(1);
    elsewhere.focus();
    rerender(<InventorySettingsPanel {...defaultProps({ onToggle, isOpen: false, returnFocusTo: opener })} />);
    expect(elsewhere).toHaveFocus();
    opener.remove();
    elsewhere.remove();
  });

  it('stays open on a tap inside it', () => {
    const onToggle = vi.fn();
    render(<InventorySettingsPanel {...defaultProps({ onToggle })} />);
    fireEvent.pointerDown(screen.getByRole('checkbox', { name: /auto-clear after save/i }));
    expect(onToggle).not.toHaveBeenCalled();
  });
});
