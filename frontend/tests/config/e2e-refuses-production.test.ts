/**
 * An e2e run pointed at production leaves its users and orgs behind, so the
 * Playwright globalSetup must refuse one before sending any request.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import assertPreconditions, { PROD_HOSTS } from '../e2e/assert-preconditions';
import playwrightConfig from '../../playwright.config';

const LOCAL = 'http://localhost:8080';
const fetchSpy = vi.fn();

describe('e2e runs refuse production', () => {
  beforeEach(() => {
    fetchSpy.mockReset().mockRejectedValue(new Error('stubbed'));
    vi.stubGlobal('fetch', fetchSpy);
  });

  afterEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
  });

  it.each([
    ['https://app.trakrf.id', ''],
    ['https://APP.trakrf.id./', `${LOCAL}/api/v1`],
    ['https://app.prod.gke.trakrf.id', ''],
    [LOCAL, 'https://app.trakrf.id/api/v1'],
  ])('refuses page %s with API "%s" without a request', async (page, api) => {
    vi.stubEnv('PLAYWRIGHT_BASE_URL', page);
    vi.stubEnv('VITE_API_URL', api);

    await expect(assertPreconditions()).rejects.toThrow('pointed at production');
    expect(fetchSpy).not.toHaveBeenCalled();
  });

  it('blocks production in every browser, for a dev server that points there', () => {
    for (const project of playwrightConfig.projects!) {
      const args = project.use?.launchOptions?.args?.join(' ');
      for (const host of PROD_HOSTS) expect(args).toContain(`MAP ${host}* ^NOTFOUND`);
    }
  });

  it.each([
    ['https://app.preview.trakrf.id', ''],
    [LOCAL, '/api/v1'],
    ['', ''],
  ])('lets page "%s" with API "%s" through to the health check', async (page, api) => {
    vi.stubEnv('PLAYWRIGHT_BASE_URL', page);
    vi.stubEnv('VITE_API_URL', api);

    await expect(assertPreconditions()).rejects.toThrow('backend is not reachable');
    expect(fetchSpy).toHaveBeenCalledOnce();
  });
});
