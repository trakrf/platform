/**
 * Camera mode end to end, with no camera and no reader.
 *
 * The browser's camera shows a generated barcode (helpers/fake-camera.ts), so
 * this covers what unit tests fake: opening a real video stream, loading the
 * decoder, and the read reaching the Scan list.
 */
import type { Locator, Page } from '@playwright/test';
import { test, expect } from './helpers/fake-camera';
import { getAuthToken, signupTestUser, uniqueId } from './fixtures/org.fixture';

// Camera mode is for phones: there it fills the screen, with the reads in a
// sheet at the bottom.
test.use({ viewport: { width: 402, height: 874 } });

/** Loading the decoder takes longest on the first read of a cold dev server. */
const FIRST_READ_TIMEOUT_MS = 15_000;
const HOLD_MS = 5_000;

/** Where the app sends its API calls, as in assert-preconditions.ts. */
function apiBase(): string {
  const configured = process.env.VITE_API_URL;
  if (configured) return configured.replace(/\/+$/, '');
  const origin = process.env.PLAYWRIGHT_BASE_URL || 'http://localhost:8080';
  return `${origin.replace(/\/+$/, '')}/api/v1`;
}

async function openCameraMode(page: Page): Promise<void> {
  await page.getByRole('button', { name: 'Camera', exact: true }).click();
}

function takeover(page: Page): Locator {
  return page.getByRole('dialog', { name: 'Camera scan' });
}

/**
 * The item in the Scan list. Not just any text with the value: the camera
 * panel may show the last read too, even when the read never got to the list.
 */
function scanListItem(page: Page, value: string): Locator {
  return page.getByTestId(`tag-${value}`);
}

test.describe('Camera scanning', () => {
  test('a label in view is added to the Scan list once', async ({ page, cameraBarcode }) => {
    await page.goto('/#scan');
    await openCameraMode(page);

    await expect(takeover(page)).toBeVisible();
    const item = scanListItem(page, cameraBarcode);
    await expect(item).toBeVisible({ timeout: FIRST_READ_TIMEOUT_MS });

    // The label never leaves the view and is decoded several times a second.
    // It is still one read.
    await page.waitForTimeout(HOLD_MS);
    await expect(page.getByTestId('camera-panel')).toHaveAttribute('data-status', 'scanning');
    await expect(page.getByTestId(/^tag-/)).toHaveCount(1);
    await expect(takeover(page).getByText('1 scanned')).toBeVisible();

    // The sheet's rows leave the count out; the page's own list shows it.
    await page.getByRole('button', { name: 'Leave camera' }).click();
    await expect(item.getByText('Count', { exact: true }).locator('..')).toHaveText('Count1');
  });

  test('X leaves Camera mode for the mode used before it', async ({ page }) => {
    await page.goto('/#scan');
    await openCameraMode(page);
    await expect(takeover(page)).toBeVisible();

    await page.getByRole('button', { name: 'Leave camera' }).click();
    await expect(takeover(page)).toHaveCount(0);
    await expect(page.getByRole('button', { name: 'RFID', exact: true })).toHaveAttribute('aria-pressed', 'true');
  });

  test('the share and settings popups open above the camera', async ({ page, cameraBarcode }) => {
    await page.goto('/#scan');
    await openCameraMode(page);
    await expect(scanListItem(page, cameraBarcode)).toBeVisible({ timeout: FIRST_READ_TIMEOUT_MS });

    const more = takeover(page).getByTestId('scan-more-menu');
    await more.click();
    await page.getByRole('menuitem', { name: 'Share as CSV' }).click();
    await expect(page.getByRole('heading', { name: 'Export CSV File' })).toBeVisible();
    await page.getByRole('button', { name: 'Close', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Export CSV File' })).toHaveCount(0);

    await more.click();
    await page.getByRole('menuitem', { name: 'Scan settings' }).click();
    await expect(page.getByText('Quick Settings')).toBeVisible();
    await page.getByRole('button', { name: 'Close settings' }).click();
    await expect(page.getByText('Quick Settings')).toHaveCount(0);
  });

  test('a label linked to an asset shows the asset name', async ({ page, cameraBarcode }) => {
    const id = uniqueId();
    const assetName = `Camera Asset ${id}`;
    await signupTestUser(page, `test-camera-${id}@example.com`, 'TestPassword123!');

    const created = await page.request.post(`${apiBase()}/assets`, {
      headers: { Authorization: `Bearer ${await getAuthToken(page)}` },
      data: {
        name: assetName,
        external_key: `CAMERA-${id}`,
        is_active: true,
        tags: [{ tag_type: 'rfid', value: cameraBarcode }],
      },
    });
    expect(created.ok(), `asset creation failed: ${created.status()} ${await created.text()}`).toBe(true);
    // The Scan page loaded its assets before this one existed; the details
    // popup reads that list, so reload to pick it up (see TEST_STRATEGY.md).
    await page.reload();

    await openCameraMode(page);

    const name = scanListItem(page, cameraBarcode).getByRole('button', { name: assetName });
    await expect(name).toBeVisible({ timeout: FIRST_READ_TIMEOUT_MS });

    // The asset's details open above the camera, and close again.
    await name.click();
    const heading = page.getByRole('heading', { name: 'Asset Details' });
    await expect(heading).toBeVisible();
    // The innermost box holding both the heading and the name is the popup itself.
    const popup = page.locator('div', { has: heading }).filter({ hasText: assetName }).last();
    await expect(popup).toBeVisible();
    await page.getByRole('button', { name: 'Close modal' }).click();
    await expect(heading).toHaveCount(0);
  });
});

test.describe('Camera scanning from 768 px up', () => {
  test.use({ viewport: { width: 1280, height: 800 } });

  test('the camera stays in the page', async ({ page }) => {
    await page.goto('/#scan');
    await openCameraMode(page);
    await expect(page.getByTestId('camera-panel')).toBeVisible();
    await expect(takeover(page)).toHaveCount(0);
  });
});
