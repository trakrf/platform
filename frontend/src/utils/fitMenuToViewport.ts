const MARGIN = 8;

/**
 * Keeps a dropdown that opens downward on screen. A banner above the toolbar
 * can push its button low on a phone held sideways, so if the menu runs past
 * the bottom, the page scrolls up by that much; what still does not fit
 * scrolls inside the menu.
 */
export function fitMenuToViewport(menu: HTMLElement): void {
  menu.style.maxHeight = '';
  const top = menu.getBoundingClientRect().top;
  const overflow = menu.getBoundingClientRect().bottom - window.innerHeight + MARGIN;
  const scroller = overflow > 0 ? scrollParent(menu) : null;
  if (scroller) {
    const before = scroller.scrollTop;
    scroller.scrollBy(0, overflow);
    // A sticky toolbar stops moving once it reaches the top; give back the
    // scroll that did not move the menu, so the list behind does not jump.
    const unused = scroller.scrollTop - before - (top - menu.getBoundingClientRect().top);
    if (unused > 0) scroller.scrollBy(0, -unused);
  }
  menu.style.maxHeight = `${Math.max(0, Math.round(window.innerHeight - menu.getBoundingClientRect().top - MARGIN))}px`;
}

function scrollParent(el: HTMLElement): HTMLElement | null {
  for (let p = el.parentElement; p; p = p.parentElement) {
    const { overflowY } = getComputedStyle(p);
    if ((overflowY === 'auto' || overflowY === 'scroll') && p.scrollHeight > p.clientHeight) return p;
  }
  return null;
}
