import { vi } from 'vitest';

/**
 * jsdom has no `matchMedia`. Stub one that answers `(min-width: Npx)` and
 * `(max-height: Npx)` queries for a screen of `width` by `height` pixels, so
 * components that switch layout with `useMediaQuery` render the layout a test
 * means. Undo with `vi.unstubAllGlobals()`.
 */
export function stubViewport(width: number, height = 800): void {
  vi.stubGlobal('matchMedia', (query: string) => {
    const minWidth = /\(min-width:\s*(\d+)px\)/.exec(query);
    const maxHeight = /\(max-height:\s*(\d+)px\)/.exec(query);
    const matches = minWidth ? width >= Number(minWidth[1]) : maxHeight ? height <= Number(maxHeight[1]) : false;
    return {
      matches,
      media: query,
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent: () => false,
    };
  });
}

/** `stubViewport` for a screen of ordinary height. */
export function stubViewportWidth(width: number): void {
  stubViewport(width);
}
