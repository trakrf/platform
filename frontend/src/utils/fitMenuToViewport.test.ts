import { describe, it, expect, afterEach } from 'vitest';
import { fitMenuToViewport } from './fitMenuToViewport';

const rect = (top: number, height: number) => ({ top, bottom: top + height, height } as DOMRect);

/**
 * A menu inside a toolbar that sticks to the top of a scrolling list: it moves
 * up with the list until the toolbar sticks `stickAfter` px later, then stays.
 */
function setup({ menuTop, menuHeight, stickAfter, maxScroll = 5000, startScroll = 0 }: { menuTop: number; menuHeight: number; stickAfter: number; maxScroll?: number; startScroll?: number }) {
  const scroller = document.createElement('div');
  scroller.style.overflowY = 'auto';
  Object.defineProperty(scroller, 'scrollHeight', { value: 2000 });
  Object.defineProperty(scroller, 'clientHeight', { value: 400 });
  const menu = document.createElement('div');
  scroller.appendChild(menu);
  document.body.appendChild(scroller);
  let scrollTop = startScroll;
  Object.defineProperty(scroller, 'scrollTop', { get: () => scrollTop });
  scroller.scrollBy = ((_x: number, y: number) => {
    scrollTop = Math.max(0, Math.min(scrollTop + y, maxScroll));
  }) as typeof scroller.scrollBy;
  menu.getBoundingClientRect = () => rect(menuTop - Math.max(0, Math.min(scrollTop, stickAfter) - Math.min(startScroll, stickAfter)), menuHeight);
  return { menu, scrollTop: () => scrollTop };
}

afterEach(() => {
  document.body.innerHTML = '';
});

describe('fitMenuToViewport', () => {
  it('scrolls the page up so a menu past the bottom comes on screen', () => {
    window.innerHeight = 402;
    const { menu, scrollTop } = setup({ menuTop: 317, menuHeight: 125, stickAfter: 200 });
    fitMenuToViewport(menu);
    expect(scrollTop()).toBe(317 + 125 - 402 + 8);
    expect(menu.getBoundingClientRect().bottom).toBeLessThanOrEqual(402 - 8);
  });

  it('stops scrolling where the toolbar sticks, so the list behind does not jump', () => {
    window.innerHeight = 360;
    const { menu, scrollTop } = setup({ menuTop: 279, menuHeight: 400, stickAfter: 50 });
    fitMenuToViewport(menu);
    expect(scrollTop()).toBe(50);
  });

  it('does not scroll a list whose toolbar is already stuck', () => {
    window.innerHeight = 360;
    const { menu, scrollTop } = setup({ menuTop: 93, menuHeight: 400, stickAfter: 0 });
    fitMenuToViewport(menu);
    expect(scrollTop()).toBe(0);
  });

  it('does not scroll back past where it started when the list is at its end', () => {
    window.innerHeight = 360;
    const { menu, scrollTop } = setup({ menuTop: 93, menuHeight: 400, stickAfter: 0, maxScroll: 600, startScroll: 600 });
    fitMenuToViewport(menu);
    expect(scrollTop()).toBe(600);
  });

  it('caps the height at the room left', () => {
    window.innerHeight = 360;
    const { menu } = setup({ menuTop: 279, menuHeight: 400, stickAfter: 50 });
    fitMenuToViewport(menu);
    expect(menu.style.maxHeight).toBe(`${360 - (279 - 50) - 8}px`);
  });
});
