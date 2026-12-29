/**
 * Deep links to one asset's details: `#assets?id=<id>`.
 *
 * App's hash router reads the tab before `?`, so the link lands on the Assets
 * tab; AssetsScreen reads `id` and opens that asset's details dialog.
 */

const ASSETS_TAB = 'assets';

export function assetHref(id: number): string {
  return `#${ASSETS_TAB}?id=${id}`;
}

/**
 * Navigate to an asset's details. Assigning the hash adds a history entry and
 * fires `hashchange`, which both App (tab switch) and a mounted AssetsScreen
 * (dialog) listen for; `history.pushState` would fire neither.
 */
export function openAsset(id: number): void {
  window.location.hash = assetHref(id);
}

/** The asset id in an `#assets?id=<id>` hash, or null when there is none. */
export function assetIdFromHash(hash: string = window.location.hash): number | null {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash;
  const queryIndex = raw.indexOf('?');
  if (queryIndex === -1 || raw.slice(0, queryIndex) !== ASSETS_TAB) return null;

  const id = new URLSearchParams(raw.slice(queryIndex + 1)).get('id');
  if (!id || !/^\d+$/.test(id)) return null;
  const parsed = Number(id);
  return parsed > 0 ? parsed : null;
}

/** Drop `?id=` from the address bar without a new history entry, staying on #assets. */
export function clearAssetIdFromHash(): void {
  if (assetIdFromHash() === null) return;
  window.history.replaceState({ tab: ASSETS_TAB }, '', `#${ASSETS_TAB}`);
}
