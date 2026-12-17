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

// Camera mode is for phones, and the phone layout is the one with a test id on
// each item.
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

    const item = scanListItem(page, cameraBarcode);
    await expect(item).toBeVisible({ timeout: FIRST_READ_TIMEOUT_MS });

    // The label never leaves the view and is decoded several times a second.
    // It is still one read.
    await page.waitForTimeout(HOLD_MS);
    await expect(page.getByTestId('camera-panel')).toHaveAttribute('data-status', 'scanning');
    await expect(page.getByTestId(/^tag-/)).toHaveCount(1);
    await expect(item.getByText('Count', { exact: true }).locator('..')).toHaveText('Count1');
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

    await openCameraMode(page);

    await expect(scanListItem(page, cameraBarcode).getByRole('button', { name: assetName })).toBeVisible({
      timeout: FIRST_READ_TIMEOUT_MS,
    });
  });
});
