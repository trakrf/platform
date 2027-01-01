/**
 * App shell layout E2E tests
 *
 * The window itself never scrolls. A page wider or taller than the window
 * scrolls inside the content area, under the header, so the header and the
 * sidebar stay put; and every sidebar entry stays reachable when the window is
 * too short for the whole nav. Signed out.
 */

import { test, expect, type Page } from '@playwright/test';
import { seedTags, type SeedTag } from './helpers/dev-stores';

const tags: SeedTag[] = Array.from({ length: 30 }, (_, i) => ({
  epc: `E2801190200000000000${1000 + i}`,
  displayEpc: `E2801190200000000000${1000 + i}`,
  rssi: -50 - i,
  count: i + 1,
  timestamp: Date.now(),
  reconciled: null,
  description: `Asset ${i}`,
  location: 'Dock',
  source: 'scan',
}));

/** How far the window and the content area can scroll, in px. */
async function scrollRoom(page: Page) {
  return page.evaluate(() => {
    const area = document.querySelector('[data-testid="content-scroll"]');
    return {
      windowX: document.documentElement.scrollWidth - window.innerWidth,
      windowY: document.documentElement.scrollHeight - window.innerHeight,
      areaX: area ? area.scrollWidth - area.clientWidth : 0,
      areaY: area ? area.scrollHeight - area.clientHeight : 0,
    };
  });
}

test.describe('App shell layout', () => {
  // 375 is a phone, 1024 has no sidebar, 1280 and 1470 are laptops with one.
  for (const width of [375, 1024, 1280, 1470]) {
    test(`the Scan page fits, and a wider page scrolls under the header, at ${width}px`, async ({ page }) => {
      await page.setViewportSize({ width, height: 800 });
      await page.goto('/#scan');
      await seedTags(page, tags);
      const area = page.getByTestId('content-scroll');
      const header = page.locator('header');
      // The Scan screen loads lazily: wait until the list and its one bottom bar
      // (the pager, or the phone scan bar) are in, and the list is taller than the window.
      const bottomBar = area.locator('.sticky.bottom-0:visible');
      await expect(area.getByText(tags[0].displayEpc).filter({ visible: true }).first()).toBeVisible();
      await expect(bottomBar).toHaveCount(1);
      await expect.poll(async () => (await scrollRoom(page)).areaY).toBeGreaterThan(0);
      // The Scan page itself fits the width at every size.
      expect((await scrollRoom(page)).areaX).toBe(0);

      // A page wider than the window still scrolls inside the content area:
      // widen the Scan page on purpose to check that.
      await page.addStyleTag({ content: '[data-testid="content-scroll"] > div > * { min-width: 2000px; }' });
      await expect.poll(async () => (await scrollRoom(page)).areaX).toBeGreaterThan(0);

      // The content area scrolls both ways; the window does not scroll at all.
      const room = await scrollRoom(page);
      expect(room.areaX).toBeGreaterThan(0);
      expect({ x: room.windowX, y: room.windowY }).toEqual({ x: 0, y: 0 });

      // The bottom bar is still pinned to the bottom of the window.
      const pinned = await bottomBar.boundingBox();
      expect(Math.round(pinned!.y + pinned!.height)).toBeLessThanOrEqual(800);
      expect(pinned!.y + pinned!.height).toBeGreaterThan(760);

      // Scrolled to the far corner, the header has not moved, and no control
      // sticks out past the page's own box: cards are as wide as their content.
      const before = await header.boundingBox();
      await area.evaluate((el) => el.scrollTo(el.scrollWidth, el.scrollHeight));
      expect(await area.evaluate((el) => el.scrollLeft)).toBeGreaterThan(0);
      expect(await header.boundingBox()).toEqual(before);
      const stickingOut = await area.evaluate((el) => {
        const right = el.firstElementChild!.getBoundingClientRect().right;
        return [...el.querySelectorAll('button, input')].filter((c) => {
          const r = c.getBoundingClientRect();
          return r.width > 0 && r.right > right + 1 && getComputedStyle(c).position !== 'fixed';
        }).length;
      });
      expect(stickingOut).toBe(0);
    });
  }

  // A CSV adds the Status column. 768 is a small tablet, 844 and 874 are iPhones held sideways.
  for (const [width, height] of [[768, 1024], [844, 390], [874, 402]]) {
    test(`the Scan page fits with a CSV loaded, at ${width}x${height}`, async ({ page }) => {
      await page.setViewportSize({ width, height });
      await page.goto('/#scan');
      await seedTags(page, tags.map((t, i) => ({ ...t, reconciled: i % 3 === 0 ? null : i % 3 === 1 })));
      const area = page.getByTestId('content-scroll');
      await expect(area.getByText('Status', { exact: true }).first()).toBeVisible();
      expect((await scrollRoom(page)).areaX).toBe(0);
      const more = await page.getByRole('button', { name: 'More actions' }).boundingBox();
      expect(more!.x + more!.width).toBeLessThanOrEqual(width);
    });
  }

  test('a page that fits does not scroll, and fills the width', async ({ page }) => {
    await page.setViewportSize({ width: 1470, height: 900 });
    await page.goto('/#settings');
    const area = page.getByTestId('content-scroll');
    await expect(area.getByRole('heading').first()).toBeVisible();
    const room = await scrollRoom(page);
    expect({ x: room.windowX, y: room.windowY, areaX: room.areaX }).toEqual({ x: 0, y: 0, areaX: 0 });

    // The screen takes the whole area inside the padding (32px a side), not
    // just the width of its own content.
    const widths = await area.evaluate((el) => ({
      area: el.clientWidth,
      screen: el.firstElementChild!.firstElementChild!.getBoundingClientRect().width,
    }));
    expect(Math.round(widths.screen)).toBe(widths.area - 64);
  });

  test('the scroll keys work without clicking into the page first', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 500 });
    await page.goto('/#help');
    const area = page.getByTestId('content-scroll');
    await expect.poll(async () => (await scrollRoom(page)).areaY).toBeGreaterThan(0);

    await page.keyboard.press('PageDown');
    await expect.poll(() => area.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);

    // Still true after going to another page from the sidebar.
    await page.getByTestId('desktop-sidebar').getByTestId('menu-item-settings').click();
    await page.getByTestId('desktop-sidebar').getByTestId('menu-item-help').click();
    await area.evaluate((el) => el.scrollTo(0, 0));
    await page.keyboard.press('PageDown');
    await expect.poll(() => area.evaluate((el) => el.scrollTop)).toBeGreaterThan(0);
  });

  test('the sidebar scrolls when the nav is taller than the window', async ({ page }) => {
    await page.setViewportSize({ width: 1470, height: 520 });
    await page.goto('/#scan');

    const sidebar = page.getByTestId('desktop-sidebar');
    const help = sidebar.getByTestId('menu-item-help');
    await expect(help).not.toBeInViewport();

    // hover() scrolls the entry into view, which only works if the list scrolls.
    await help.hover();
    await expect(help).toBeInViewport({ ratio: 1 });

    // The tooltip opens beside the sidebar and is not clipped by the scrolling list.
    const tooltip = sidebar.getByRole('tooltip');
    await expect(tooltip).toBeInViewport({ ratio: 1 });
    const box = await tooltip.boundingBox();
    const sidebarBox = await sidebar.boundingBox();
    expect(box!.x).toBeGreaterThanOrEqual(sidebarBox!.x + sidebarBox!.width - 24);

    await help.click();
    await expect(page).toHaveURL(/#help$/);
  });
});
