import { describe, it, expect, beforeEach, vi } from 'vitest';
import { assetHref, openAsset, assetIdFromHash, clearAssetIdFromHash } from './assetLink';

describe('assetLink', () => {
  beforeEach(() => {
    window.history.replaceState(null, '', '#assets');
  });

  it('builds an #assets?id= href', () => {
    expect(assetHref(5)).toBe('#assets?id=5');
  });

  it('openAsset sets the hash and fires hashchange', async () => {
    const onHashChange = vi.fn();
    window.addEventListener('hashchange', onHashChange);

    openAsset(42);

    expect(window.location.hash).toBe('#assets?id=42');
    await vi.waitFor(() => expect(onHashChange).toHaveBeenCalled());
    window.removeEventListener('hashchange', onHashChange);
  });

  it('reads the id from an assets hash', () => {
    expect(assetIdFromHash('#assets?id=5')).toBe(5);
    expect(assetIdFromHash('assets?id=7&x=1')).toBe(7);
  });

  it('ignores hashes without a valid id or for another tab', () => {
    expect(assetIdFromHash('#assets')).toBeNull();
    expect(assetIdFromHash('#assets?id=')).toBeNull();
    expect(assetIdFromHash('#assets?id=abc')).toBeNull();
    expect(assetIdFromHash('#assets?id=0')).toBeNull();
    expect(assetIdFromHash('#reports-history?id=5')).toBeNull();
  });

  it('defaults to the current location hash', () => {
    window.history.replaceState(null, '', '#assets?id=9');
    expect(assetIdFromHash()).toBe(9);
  });

  it('clears the id but stays on #assets', () => {
    window.history.replaceState(null, '', '#assets?id=9');
    clearAssetIdFromHash();
    expect(window.location.hash).toBe('#assets');
  });

  it('leaves other hashes alone when clearing', () => {
    window.history.replaceState(null, '', '#locate?epc=AB');
    clearAssetIdFromHash();
    expect(window.location.hash).toBe('#locate?epc=AB');
  });
});
