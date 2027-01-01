/**
 * Inventory Save Flow E2E Tests
 *
 * Tests the complete flow of:
 * 1. Scanning tags anonymously
 * 2. Logging in and verifying enrichment
 * 3. Saving inventory to a location
 *
 * Prerequisites:
 * - Backend API running on http://localhost:8080
 * - Frontend dev server running on http://localhost:5173
 * - BLE bridge server running for hardware tests
 * - CS108 RFID reader connected with test tags 10018-10023
 */

import { test, expect, type Page } from '@playwright/test';
import { connectToDevice, disconnectDevice } from './helpers/connection';
import { simulateTriggerPress, simulateTriggerRelease } from './helpers/trigger-utils';
import { HARDWARE_TEST_TIMEOUT_MS } from './e2e.config';
import {
  clearAuthState,
  uniqueId,
  signupTestUser,
  loginTestUser,
  getAuthToken,
} from './fixtures/org.fixture';

/**
 * Resolve the API base URL from PLAYWRIGHT_BASE_URL when running against a
 * remote deployment (preview, gke, staging). Falls back to localhost:8080 for
 * local runs. Mirrors the pattern in location.fixture.ts.
 */
function getApiBaseUrl(): string {
  const base = process.env.PLAYWRIGHT_BASE_URL || 'http://localhost:8080';
  return `${base.replace(/\/$/, '')}/api/v1`;
}

interface TestAsset {
  id: number;
  name: string;
  rfidTag: string;
}

interface TestLocation {
  id: number;
  name: string;
  rfidTag?: string;
}

/**
 * Create a test location via API
 */
async function createTestLocation(
  page: Page,
  name: string,
  rfidTag?: string
): Promise<TestLocation> {
  const token = await getAuthToken(page);

  // `tag_type`, not `type`. The v1 API rename landed and this fixture did not
  // follow, so every asset creation here failed with
  // `unknown field "type" in request body` — a 400 that reads as a test
  // asserting something wrong rather than a fixture describing a shape the API
  // stopped accepting. See shared.TagRequest.
  const tags = rfidTag ? [{ tag_type: 'rfid', value: rfidTag }] : [];

  const response = await page.request.post(`${getApiBaseUrl()}/locations`, {
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
    },
    data: {
      name,
      external_key: `LOC-${uniqueId()}`,
      is_active: true,
      tags,
    },
  });

  if (!response.ok()) {
    const text = await response.text();
    throw new Error(`Failed to create location: ${response.status()} - ${text}`);
  }

  const data = await response.json();
  return {
    id: data.data.id,
    name: data.data.name,
    rfidTag,
  };
}

/**
 * Create a test asset via API with RFID identifier
 * Uses the raw EPC value (no transformation)
 */
async function createTestAsset(
  page: Page,
  name: string,
  rfidEpc: string
): Promise<TestAsset> {
  const token = await getAuthToken(page);

  const response = await page.request.post(`${getApiBaseUrl()}/assets`, {
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
    },
    data: {
      name,
      external_key: `ASSET-${uniqueId()}`,
      is_active: true,
      tags: [{ tag_type: 'rfid', value: rfidEpc }],
    },
  });

  if (!response.ok()) {
    const text = await response.text();
    throw new Error(`Failed to create asset: ${response.status()} - ${text}`);
  }

  const data = await response.json();
  return {
    id: data.data.id,
    name: data.data.name,
    rfidTag: rfidEpc,
  };
}

/**
 * Wait for tag enrichment to complete
 * Checks that tags have assetId or locationId populated
 */
async function waitForEnrichment(page: Page, timeout = 10000): Promise<void> {
  await page.waitForFunction(
    () => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tags = stores?.tagStore?.getState().tags || [];
      // Check if any tags have been enriched
      return tags.some(
        (t: any) => t.assetId !== undefined || t.locationId !== undefined
      );
    },
    { timeout }
  );
}

test.describe('Inventory Save Flow', () => {
  // Shares one hardware connection across all four tests, so the whole describe
  // carries the hardware budget - connect + bring-up alone costs ~20s, and the
  // scanning tests add real read time on top (TRA-1148 item 5).
  test.describe.configure({ timeout: HARDWARE_TEST_TIMEOUT_MS });

  // Force serial execution - tests depend on each other
  test.describe.configure({ mode: 'serial' });

  const testId = uniqueId();
  const testEmail = `test-save-${testId}@example.com`;
  const testPassword = 'TestPassword123!';
  const testOrgName = `Test Org ${testId}`;

  let testLocation: TestLocation;
  let testAssets: TestAsset[];
  let scannedEpcs: string[] = [];
  let sharedPage: Page;

  test.beforeAll(async ({ browser }) => {
    console.log('[InventorySave] Setting up test user...');
    sharedPage = await browser.newPage();

    // Create test user and org first
    await signupTestUser(sharedPage, testEmail, testPassword, testOrgName);

    // Create test location (no RFID tag - we'll use manual selection)
    testLocation = await createTestLocation(sharedPage, `Warehouse ${testId}`);
    console.log(`[InventorySave] Created location: ${testLocation.name} (ID: ${testLocation.id})`);

    // NOTE: We don't create assets here - we'll scan first to get real EPCs,
    // then create assets that match those EPCs
    testAssets = [];

    // Clear auth state to start tests as anonymous
    await clearAuthState(sharedPage);
    await sharedPage.reload({ waitUntil: 'networkidle' });
  });

  test.afterAll(async () => {
    if (sharedPage) {
      await sharedPage.close();
    }
  });

  test('1. scan tags anonymously to discover real EPCs @hardware @critical', async () => {
    // Navigate to inventory while anonymous
    await sharedPage.goto('/#scan');
    await sharedPage.waitForTimeout(500);

    // Verify we're anonymous
    const isAuthenticated = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      return stores?.authStore?.getState().isAuthenticated ?? false;
    });
    expect(isAuthenticated).toBe(false);
    console.log('[Test] Starting anonymous, connecting to device...');

    // Connect to device
    await connectToDevice(sharedPage);

    // Wait for mode change to inventory
    await sharedPage.waitForFunction(
      () => {
        const stores = (window as any).__ZUSTAND_STORES__;
        return stores?.deviceStore?.getState().readerMode === 'Inventory';
      },
      { timeout: 10000 }
    );

    // Clear any existing tags
    await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      stores?.tagStore?.getState().clearTags();
    });

    // Scan tags
    console.log('[Test] Scanning tags to discover EPCs...');
    await simulateTriggerPress(sharedPage);
    await sharedPage.waitForTimeout(3000);
    await simulateTriggerRelease(sharedPage);
    await sharedPage.waitForTimeout(500);

    // Get scanned tags - save EPCs for asset creation
    const scanResult = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tags = stores?.tagStore?.getState().tags || [];
      return {
        count: tags.length,
        epcs: tags.map((t: any) => t.epc),
        tags: tags.map((t: any) => ({
          epc: t.epc,
          type: t.type,
          assetId: t.assetId,
        })),
      };
    });

    console.log(`[Test] Discovered ${scanResult.count} EPCs:`, scanResult.epcs.slice(0, 5));
    expect(scanResult.count).toBeGreaterThan(0);

    // Save EPCs for later tests
    scannedEpcs = scanResult.epcs;

    // Verify tags are NOT enriched (anonymous user)
    const unenrichedCount = scanResult.tags.filter((t: any) => t.assetId === undefined).length;
    expect(unenrichedCount).toBe(scanResult.count);
    console.log('[Test] Confirmed tags are unenriched (anonymous)');

    // Navigate to settings (idle) before disconnecting
    await sharedPage.click('button[data-testid="menu-item-settings"]');
    await sharedPage.waitForTimeout(500);

    // Disconnect device
    await disconnectDevice(sharedPage);
  });

  test('2. login, create assets, verify enrichment, and save @hardware @critical', async () => {
    // Log in first to create assets
    console.log('[Test] Logging in to create assets...');
    await loginTestUser(sharedPage, testEmail, testPassword);

    // Create assets using the real EPCs we discovered
    const epcsToUse = scannedEpcs.slice(0, 3); // Use first 3 EPCs
    console.log('[Test] Creating assets for EPCs:', epcsToUse);

    for (let i = 0; i < epcsToUse.length; i++) {
      const asset = await createTestAsset(
        sharedPage,
        `Test Asset ${i + 1} - ${testId}`,
        epcsToUse[i]
      );
      testAssets.push(asset);
      console.log(`[Test] Created asset: ${asset.name} (ID: ${asset.id}, EPC: ${asset.rfidTag})`);
    }

    // Reload the Scan tab - tags should still be in localStorage.
    //
    // `reload()`, not `goto('/#scan')`. loginTestUser already leaves the page on
    // `/#scan`, so navigating there again differs only in the fragment: a
    // same-document navigation that re-mounts nothing and re-runs no module. The
    // line below claimed to navigate for months and measurably did not, so
    // nothing here re-triggered enrichment after the assets were created and the
    // 10 s wait had no path to success (TRA-1191).
    await sharedPage.reload();
    await sharedPage.waitForTimeout(1000);

    // Wait for enrichment to happen
    console.log('[Test] Waiting for enrichment...');
    try {
      await waitForEnrichment(sharedPage, 10000);
      console.log('[Test] Enrichment detected!');
    } catch (e) {
      console.log('[Test] Enrichment did not complete in time');
    }

    // Check enrichment result
    const enrichedResult = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tags = stores?.tagStore?.getState().tags || [];
      return {
        count: tags.length,
        tags: tags.map((t: any) => ({
          epc: t.epc,
          type: t.type,
          assetId: t.assetId,
          assetName: t.assetName,
        })),
        enrichedAssets: tags.filter((t: any) => t.assetId !== undefined).length,
      };
    });

    console.log('[Test] Enrichment result:', JSON.stringify(enrichedResult.tags.slice(0, 5)));
    console.log(`[Test] Enriched: ${enrichedResult.enrichedAssets} assets out of ${enrichedResult.count} tags`);

    // We created 3 assets, so at least 3 should be enriched
    expect(enrichedResult.enrichedAssets).toBeGreaterThanOrEqual(3);

    // --- Part 2: Test location selection and Save button state ---
    console.log('[Test] Testing Save button state...');

    // Get current tag state
    const tagState = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tags = stores?.tagStore?.getState().tags || [];
      return {
        total: tags.length,
        assets: tags.filter((t: any) => t.type === 'asset').length,
      };
    });

    console.log(`[Test] Tag state: ${tagState.total} total, ${tagState.assets} assets`);

    // Find the Save button
    const saveButton = sharedPage.locator('button:has-text("Save")');
    await expect(saveButton).toBeVisible();

    // Without a location selected, Save should be disabled
    const isDisabledBefore = await saveButton.isDisabled();
    console.log(`[Test] Save button disabled (no location): ${isDisabledBefore}`);
    expect(isDisabledBefore).toBe(true);

    // Select a location from the dropdown (Menu button says "Select" or "Change")
    const locationSelect = sharedPage.locator('button:has-text("Select"), button:has-text("Change")').first();
    await expect(locationSelect).toBeVisible({ timeout: 5000 });
    await locationSelect.click();
    await sharedPage.waitForTimeout(300);

    // Select the test location from the dropdown menu
    const locationOption = sharedPage.locator(`button:has-text("${testLocation.name}")`);
    await expect(locationOption).toBeVisible({ timeout: 5000 });
    await locationOption.click();
    await sharedPage.waitForTimeout(300);

    // Now Save should be enabled (if we have assets)
    if (tagState.assets > 0) {
      const isDisabledAfter = await saveButton.isDisabled();
      console.log(`[Test] Save button disabled (with location): ${isDisabledAfter}`);
      expect(isDisabledAfter).toBe(false);
    }

    // --- Part 3: Actually save the inventory ---
    console.log('[Test] Saving inventory...');

    // Get saveable count
    const saveableCount = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tags = stores?.tagStore?.getState().tags || [];
      return tags.filter((t: any) => t.type === 'asset' && t.assetId).length;
    });

    console.log(`[Test] Saveable assets: ${saveableCount}`);
    expect(saveableCount).toBeGreaterThan(0);

    // Click Save button
    await expect(saveButton).toBeEnabled();
    await saveButton.click();

    // Wait for success toast (react-hot-toast uses role="status" for success toasts)
    const toast = sharedPage.locator('[role="status"]:has-text("saved")');
    await expect(toast).toBeVisible({ timeout: 10000 });

    const toastText = await toast.textContent();
    console.log(`[Test] Toast message: ${toastText}`);
    expect(toastText).toContain('saved');

    // After a save, the More actions menu (where Clear lives) pulses
    const moreMenu = sharedPage.getByTestId('scan-more-menu');
    const hasPulse = await moreMenu.evaluate((el) =>
      el.classList.contains('pulse-attention')
    );
    console.log(`[Test] More actions menu has pulse: ${hasPulse}`);
  });

  test('3. switching orgs clears tag store entirely', async () => {
    // Per TRA-318, central invalidation clears all org-scoped data on org switch.
    // We never carry tag context across orgs — verify the store goes to zero.

    console.log('[Test] Logging in for org switch test...');
    await loginTestUser(sharedPage, testEmail, testPassword);

    await sharedPage.goto('/#scan');
    await sharedPage.waitForTimeout(1000);

    // Inject mock tags directly into the store
    await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tagStore = stores?.tagStore;
      if (!tagStore) throw new Error('tagStore not exposed; runs in dev or a non-prod env (ENVIRONMENT_LABEL) per the test-hook gate');
      tagStore.getState().clearTags();
      tagStore.getState().setTags([
        {
          epc: 'ORG_TEST_0000000000001',
          displayEpc: 'ORG_TEST_0000000000001',
          count: 1,
          source: 'rfid',
          type: 'asset',
          assetId: 99999,
          assetName: 'Old Org Asset',
          timestamp: Date.now(),
        },
        {
          epc: 'ORG_TEST_0000000000002',
          displayEpc: 'ORG_TEST_0000000000002',
          count: 1,
          source: 'rfid',
          type: 'location',
          locationId: 88888,
          locationName: 'Old Org Location',
          timestamp: Date.now(),
        },
      ]);
    });

    const beforeSwitch = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      return { count: stores?.tagStore?.getState().tags.length ?? 0 };
    });
    console.log('[Test] Before org switch:', beforeSwitch);
    expect(beforeSwitch.count).toBe(2);

    // Drive the real org-switch path — orgStore.createOrg + switchOrg fire
    // central invalidation (`invalidateAllOrgScopedData`) which clears every
    // org-scoped store, including tags.
    const newOrgId = await sharedPage.evaluate(async (name: string) => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const orgStore = stores?.orgStore;
      if (!orgStore) throw new Error('orgStore not exposed');
      const newOrg = await orgStore.getState().createOrg(name);
      await orgStore.getState().switchOrg(newOrg.id);
      return newOrg.id;
    }, `New Org ${testId}`);
    console.log('[Test] Created + switched to new org:', newOrgId);

    // Allow any post-switch state settling (profile refetch, derived sync)
    await sharedPage.waitForTimeout(500);

    const afterSwitch = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      return { count: stores?.tagStore?.getState().tags.length ?? 0 };
    });
    console.log('[Test] After org switch:', afterSwitch);

    expect(afterSwitch.count).toBe(0);
    console.log('[Test] Org switch correctly cleared tag store');
  });

  // Per TRA-318/TRA-527: we explicitly never carry tag context across org
  // switches. A "switch back and re-enrich the original org's tags" test was
  // dropped here because that flow doesn't exist in the product — central
  // invalidation wipes the tag store on every switch. Real users rescan after
  // switching; there is nothing to verify in a "carry-over" path.

  test('4. anonymous user cannot save, and is offered a trial instead', async () => {
    /*
     * Rewritten (TRA-1191). This test asserted that an anonymous user could
     * CLICK Save and be redirected to `#login`, storing `redirectAfterLogin`.
     * That flow no longer exists and should not: saving an asset's location is
     * firmly behind the paywall. An anonymous user may read tags and locate,
     * but has no access to asset data at all, and so none to asset-location
     * data either. A Save control they can press is the wrong affordance.
     *
     * TRA-948 replaced it with `<PaidGate>`: the control renders grayed and
     * inert, and a click-capturing overlay opens a value-led upsell whose CTA
     * goes to `#signup`, not `#login`.
     *
     * The old assertion had not run in a long time — test 2 failed first and
     * serial mode skipped everything after it — so it sat green-by-absence
     * while asserting a design that had been deliberately removed. Verified
     * against main's source that its failure predates this branch.
     */
    // Clear auth state
    await clearAuthState(sharedPage);
    await sharedPage.reload({ waitUntil: 'networkidle' });

    // Navigate to inventory
    await sharedPage.goto('/#scan');
    await sharedPage.waitForTimeout(500);

    // Verify anonymous
    const isAuthenticated = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      return stores?.authStore?.getState().isAuthenticated ?? false;
    });
    expect(isAuthenticated).toBe(false);

    // Add some mock tags directly to store (simulating scan)
    await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      const tagStore = stores?.tagStore;
      if (tagStore) {
        tagStore.getState().addTag({
          epc: 'MOCK0000000000000001',
          rssi: -55,
          count: 1,
        });
      }
    });

    await sharedPage.waitForTimeout(500);

    // The tag is in the store, so the list is not empty — the Save control is
    // disabled because the user is anonymous, not because there is nothing to
    // save. Asserted so a future empty-list bug cannot pass this test.
    const tagCount = await sharedPage.evaluate(() => {
      const stores = (window as any).__ZUSTAND_STORES__;
      return stores?.tagStore?.getState().tags.length ?? 0;
    });
    expect(tagCount, 'the injected tag must be in the store').toBeGreaterThan(0);

    // Save is present but inert, and says why.
    const saveButton = sharedPage.locator('button:has-text("Save")').last();
    await expect(saveButton).toBeVisible();
    await expect(saveButton).toBeDisabled();
    await expect(saveButton).toHaveAttribute('title', 'Log in to save scans');

    // The affordance an anonymous user actually gets is the paid-gate overlay.
    const overlay = sharedPage.locator('[data-testid="paid-gate-overlay"]').last();
    await expect(overlay).toBeVisible();
    await overlay.click();

    // A value-led prompt, not a navigation.
    const upsell = sharedPage.locator('[role="dialog"]').filter({ hasText: 'free trial' });
    await expect(upsell).toBeVisible();
    expect(sharedPage.url()).toContain('#scan');

    // And its CTA offers a trial — #signup, not #login. The paywall is the
    // point: there is no logged-out path to saving asset-location data.
    await upsell.getByRole('button', { name: 'Start free trial' }).click();
    await sharedPage.waitForURL(/#signup/, { timeout: 5000 });
    console.log('[Test] Anonymous save offered a trial and routed to signup');
  });
});
