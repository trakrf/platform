import { vi } from 'vitest';

/**
 * jsdom has no `matchMedia`. Stub one that answers `(min-width: Npx)` queries
 * for a screen of `width` pixels, so components that switch layout with
 * `useMediaQuery` render the layout a test means. Undo with `vi.unstubAllGlobals()`.
 */
export function stubViewportWidth(width: number): void {
  vi.stubGlobal('matchMedia', (query: string) => {
    const min = /\(min-width:\s*(\d+)px\)/.exec(query);
    return {
      matches: min ? width >= Number(min[1]) : false,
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
