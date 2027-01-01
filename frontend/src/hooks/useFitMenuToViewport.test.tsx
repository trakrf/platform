import '@testing-library/jest-dom';
import { describe, it, expect, afterEach } from 'vitest';
import { render, screen, cleanup, act } from '@testing-library/react';
import { useFitMenuToViewport } from './useFitMenuToViewport';

function Menu() {
  const ref = useFitMenuToViewport();
  return <div ref={ref} data-testid="menu" />;
}

afterEach(cleanup);

describe('useFitMenuToViewport', () => {
  it('fits the menu again when the screen turns while it is open', () => {
    window.innerHeight = 844;
    render(<Menu />);
    expect(screen.getByTestId('menu').style.maxHeight).toBe('836px');
    act(() => {
      window.innerHeight = 360;
      window.dispatchEvent(new Event('resize'));
    });
    expect(screen.getByTestId('menu').style.maxHeight).toBe('352px');
  });
});
