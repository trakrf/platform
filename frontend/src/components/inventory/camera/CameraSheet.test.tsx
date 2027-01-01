import '@testing-library/jest-dom';
import { describe, it, expect, afterEach, beforeAll, afterAll, vi } from 'vitest';
import { render, screen, fireEvent, cleanup, act } from '@testing-library/react';
import { CameraSheet } from './CameraSheet';

// jsdom has no PointerEvent, so pointer events would lose clientY and button.
class TestPointerEvent extends MouseEvent {
  pointerId: number;
  constructor(type: string, init: PointerEventInit = {}) {
    super(type, init);
    this.pointerId = init.pointerId ?? 1;
  }
}
const realPointerEvent = window.PointerEvent;
beforeAll(() => { window.PointerEvent = TestPointerEvent as unknown as typeof PointerEvent; });
afterAll(() => { window.PointerEvent = realPointerEvent; });
afterEach(cleanup);

/** Moves the pointer from y0 to y1 in steps of 10 px, 16 ms apart. */
function drag(el: Element, y0: number, y1: number, opts: { pauseMs?: number } = {}) {
  let t = 1000;
  const step = y1 > y0 ? 10 : -10;
  fireEvent.pointerDown(el, { clientY: y0, button: 0, buttons: 1, timeStamp: t });
  for (let y = y0 + step; step > 0 ? y <= y1 : y >= y1; y += step) {
    t += 16;
    fireEvent.pointerMove(el, { clientY: y, buttons: 1, timeStamp: t });
  }
  fireEvent.pointerUp(el, { clientY: y1, button: 0, timeStamp: t + (opts.pauseMs ?? 16) });
}

const sheet = () => screen.getByTestId('camera-sheet');

describe('CameraSheet', () => {
  it('starts at auto with the handle collapsed', () => {
    render(<CameraSheet rowCount={0} header={() => 'h'}>{() => 'rows'}</CameraSheet>);
    expect(sheet()).toHaveAttribute('data-mode', 'auto');
    expect(screen.getByRole('button', { name: 'Show more of the list' })).toHaveAttribute('aria-expanded', 'false');
  });

  it('the handle opens it full and closes it to auto', () => {
    render(<CameraSheet rowCount={0} header={() => 'h'}>{() => 'rows'}</CameraSheet>);
    fireEvent.click(screen.getByRole('button', { name: 'Show more of the list' }));
    expect(sheet()).toHaveAttribute('data-mode', 'full');
    const handle = screen.getByRole('button', { name: 'Show less of the list' });
    expect(handle).toHaveAttribute('aria-expanded', 'true');
    fireEvent.click(handle);
    expect(sheet()).toHaveAttribute('data-mode', 'auto');
  });

  it('passes the mode to header and rows', () => {
    render(<CameraSheet rowCount={0} header={(m) => `header-${m}`}>{(m) => `rows-${m}`}</CameraSheet>);
    expect(screen.getByText('header-auto')).toBeInTheDocument();
    expect(screen.getByText('rows-auto')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show more of the list' }));
    expect(screen.getByText('header-full')).toBeInTheDocument();
    expect(screen.getByText('rows-full')).toBeInTheDocument();
  });

  it('the handle is a real button, so Enter and Space work', () => {
    render(<CameraSheet rowCount={0} header={() => 'h'}>{() => 'rows'}</CameraSheet>);
    const handle = screen.getByRole('button', { name: 'Show more of the list' });
    expect(handle.tagName).toBe('BUTTON');
    expect(handle).toHaveAttribute('type', 'button');
  });

  it('a tap on a button in the count row does not move the sheet', () => {
    render(
      <CameraSheet rowCount={0} header={(_m, drag) => <div {...drag}><button type="button">Save</button></div>}>
        {() => 'rows'}
      </CameraSheet>,
    );
    const save = screen.getByRole('button', { name: 'Save' });
    fireEvent.pointerDown(save, { clientY: 500, pointerId: 1 });
    fireEvent.pointerUp(save, { clientY: 500, pointerId: 1 });
    fireEvent.click(save);
    expect(sheet()).toHaveAttribute('data-mode', 'auto');
  });

  it('a tap on the count row opens it full', () => {
    render(
      <CameraSheet rowCount={0} header={(_m, drag) => <div data-testid="count" {...drag}>3 scanned</div>}>
        {() => 'rows'}
      </CameraSheet>,
    );
    const count = screen.getByTestId('count');
    fireEvent.pointerDown(count, { clientY: 500, pointerId: 1 });
    fireEvent.pointerUp(count, { clientY: 500, pointerId: 1 });
    expect(sheet()).toHaveAttribute('data-mode', 'full');
  });

  it('a slow drag down from auto, held still, settles at the strip', () => {
    render(<CameraSheet rowCount={0} header={(_m, d) => <div data-testid="count" {...d}>0 scanned</div>}>{() => 'rows'}</CameraSheet>);
    drag(screen.getByTestId('count'), 500, 800, { pauseMs: 300 });
    expect(sheet()).toHaveAttribute('data-mode', 'strip');
  });

  it('a drag on the handle is not undone by the click that follows, and a later click still works', () => {
    vi.useFakeTimers();
    render(<CameraSheet rowCount={0} header={() => 'h'}>{() => 'rows'}</CameraSheet>);
    const handle = screen.getByRole('button', { name: 'Show more of the list' });
    drag(handle, 500, 100);
    fireEvent.click(handle);
    expect(sheet()).toHaveAttribute('data-mode', 'full');
    // No click came after a drag that ended: the next click (or Enter) must still work.
    drag(screen.getByRole('button', { name: 'Show less of the list' }), 100, 500, { pauseMs: 300 });
    act(() => { vi.runAllTimers(); });
    fireEvent.click(screen.getByRole('button', { name: /of the list/ }));
    expect(sheet()).toHaveAttribute('data-mode', 'full');
    vi.useRealTimers();
  });

  it('pressing inside an open menu in the count row does not move the sheet', () => {
    render(
      <CameraSheet rowCount={0} header={(_m, d) => <div {...d}><div role="menu"><span data-testid="gap">·</span></div></div>}>
        {() => 'rows'}
      </CameraSheet>,
    );
    const gap = screen.getByTestId('gap');
    fireEvent.pointerDown(gap, { clientY: 500, button: 0, buttons: 1 });
    fireEvent.pointerUp(gap, { clientY: 500, button: 0 });
    expect(sheet()).toHaveAttribute('data-mode', 'auto');
  });

  it('a right click on the count row does not move the sheet', () => {
    render(<CameraSheet rowCount={0} header={(_m, d) => <div data-testid="count" {...d}>0</div>}>{() => 'rows'}</CameraSheet>);
    const count = screen.getByTestId('count');
    fireEvent.pointerDown(count, { clientY: 500, button: 2, buttons: 2 });
    fireEvent.pointerUp(count, { clientY: 500, button: 2 });
    expect(sheet()).toHaveAttribute('data-mode', 'auto');
  });

  it('moving a mouse with no button held does not drag', () => {
    render(<CameraSheet rowCount={0} header={(_m, d) => <div data-testid="count" {...d}>0</div>}>{() => 'rows'}</CameraSheet>);
    const count = screen.getByTestId('count');
    fireEvent.pointerDown(count, { clientY: 500, button: 0, buttons: 1 });
    // released outside: no pointerup reached the row
    fireEvent.pointerMove(count, { clientY: 300, buttons: 0 });
    fireEvent.pointerMove(count, { clientY: 100, buttons: 0 });
    fireEvent.pointerUp(count, { clientY: 100, button: 0 });
    expect(sheet()).toHaveAttribute('data-mode', 'auto');
  });
});
