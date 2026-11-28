import { expect, test, type Page } from '@playwright/test';

// Responsive layout against the seeded stack: below 720 px one column
// everywhere, a one-row header with a menu, and touch targets of at least
// 44 px; from 1100 px the dashboard has three cards per row and the server
// page two columns (Live | Status) above the full-width Device panel. At
// no width does the document scroll sideways (tables and charts scroll
// inside their own container). Screenshots go to SHOT_DIR (compose mounts it).

const SHOT_DIR = process.env.SHOT_DIR ?? 'screenshots';
const WIDTHS = [
  { w: 390, h: 844 },
  { w: 1440, h: 900 },
];
// Unknown paths answer 404 from the server; the in-app not-found page (by history navigation) is checked in routes.spec.ts.
const PUBLIC_PAGES = ['/', '/compare', '/graphs', '/server/1', '/server/2', '/server/3', '/server/999'];

async function columns(page: Page, testid: string): Promise<number> {
  return page.getByTestId(testid).evaluate((el) => getComputedStyle(el).gridTemplateColumns.trim().split(/\s+/).length);
}

async function expectNoHorizontalScroll(page: Page, what = 'document') {
  const o = await page.evaluate(() => ({
    sw: document.documentElement.scrollWidth,
    cw: document.documentElement.clientWidth,
  }));
  expect(o.sw, `${what} must not scroll horizontally`).toBeLessThanOrEqual(o.cw);
}

/**
 * Primary controls below 720 px: buttons, selects, checkboxes, radios
 * (their segment) and button-like links in the page and its header are at
 * least 44 px tall. Inline text links, chart legends and controls inside
 * running text are left out.
 */
async function expectTouchTargets(page: Page, what: string) {
  const small = await page.evaluate(() => {
    const out: string[] = [];
    const sel = 'main button, main select, main input[type=checkbox], main .seg > label, header button, header nav a, main a.btn, main .btn';
    for (const el of document.querySelectorAll<HTMLElement>(sel)) {
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0) continue;
      if (el.closest('.u-legend, p, td, .chart')) continue;
      // A checkbox counts by its label row.
      const box = el instanceof HTMLInputElement ? (el.closest('label') ?? el).getBoundingClientRect() : r;
      if (box.height < 43.5) out.push(`${el.tagName.toLowerCase()} "${(el.textContent ?? '').trim().slice(0, 24)}" ${Math.round(box.height)} px`);
    }
    return out;
  });
  expect(small, `${what}: controls under 44 px`).toEqual([]);
}

async function shot(page: Page, name: string) {
  // Let charts settle after the last resize.
  await page.waitForTimeout(300);
  await page.screenshot({ path: `${SHOT_DIR}/task9-${name}.png`, fullPage: true });
}

for (const { w, h } of WIDTHS) {
  const narrow = w < 720;

  test.describe(`at ${w} px`, () => {
    // Dark is the product default; headless Chromium reports a light system
    // preference, so the matrix pins dark and the light run below uses the toggle.
    test.use({ viewport: { width: w, height: h }, colorScheme: 'dark' });

    test('dashboard', async ({ page }) => {
      await page.goto('/');
      await expect(page.getByTestId('card-1')).toBeVisible();
      await expect(page.getByTestId('card-2')).toBeVisible();
      await expect(page.getByTestId('chart-offset').locator('canvas').first()).toBeVisible();
      expect(await columns(page, 'cards')).toBe(narrow ? 1 : 3);
      expect(await columns(page, 'graph-grid')).toBe(narrow ? 1 : 2);
      // Hero: the face switch sits below the face when narrow, beside it when wide.
      const face = await page.getByTestId('face-area').boundingBox();
      const sw = page.getByRole('group', { name: 'Clock face' });
      if (await sw.count()) {
        const s = (await sw.boundingBox())!;
        if (narrow) expect(s.y).toBeGreaterThanOrEqual(face!.y + face!.height - 1);
        else expect(s.x).toBeGreaterThanOrEqual(face!.x + face!.width - 1);
      }
      await expectNoHorizontalScroll(page);
      if (narrow) await expectTouchTargets(page, 'dashboard');
      await shot(page, `dashboard-${w}`);
    });

    test('server page', async ({ page }) => {
      await page.goto('/server/1');
      await expect(page.getByTestId('status-detail')).toBeVisible();
      await expect(page.getByTestId('chart-offset').locator('canvas').first()).toBeVisible();
      // Two columns (Live | Status) on desktop, one on phones; the Device panel is open without a click.
      expect(await columns(page, 'server-layout')).toBe(narrow ? 1 : 2);
      const live = (await page.getByTestId('live-panel').boundingBox())!;
      const status = (await page.getByTestId('status-detail').boundingBox())!;
      if (narrow) expect(status.y).toBeGreaterThan(live.y + live.height - 1);
      else {
        expect(Math.abs(status.y - live.y)).toBeLessThan(2);
        expect(status.x).toBeGreaterThan(live.x + live.width - 1);
      }
      await expect(page.getByTestId('device-panel').getByTestId('device-status')).toBeVisible();
      await expect(page.getByTestId('device-details')).toBeVisible();
      const device = (await page.getByTestId('device-panel').boundingBox())!;
      // Full width below Live and Status on desktop; between them on phones.
      if (narrow) {
        expect(device.y).toBeGreaterThan(live.y + live.height - 1);
        expect(status.y).toBeGreaterThan(device.y + device.height - 1);
      } else {
        expect(device.y).toBeGreaterThan(Math.max(live.y + live.height, status.y + status.height) - 1);
        expect(device.width).toBeGreaterThan(live.width + status.width);
      }
      expect(await columns(page, 'graph-grid')).toBe(narrow ? 1 : 2);
      await expectNoHorizontalScroll(page);
      if (narrow) await expectTouchTargets(page, 'server page');
      await shot(page, `server-${w}`);
    });

    test('compare', async ({ page }) => {
      await page.goto('/compare');
      await expect(page.getByTestId('chart-overlay').locator('canvas').first()).toBeVisible();
      await expect(page.getByTestId('matrix')).toBeVisible();
      await expectNoHorizontalScroll(page);
      if (narrow) await expectTouchTargets(page, 'compare');
      await shot(page, `compare-${w}`);
    });

    test('every public page fits the width', async ({ page }) => {
      for (const path of PUBLIC_PAGES) {
        await page.goto(path);
        await expect(page.locator('main')).toBeVisible();
        await page.waitForTimeout(500);
        await expectNoHorizontalScroll(page, path);
      }
      await page.goto('/graphs');
      await expect(page.getByTestId('graph-lab-offset')).toBeVisible();
      await expectNoHorizontalScroll(page, '/graphs');
      if (narrow) await expectTouchTargets(page, '/graphs');
    });

    test('kiosk analog face', async ({ page }) => {
      await page.goto('/clock/analog');
      await expect(page.getByTestId('analog')).toBeVisible();
      await expect(page.getByTestId('kiosk')).toHaveAttribute('data-state', 'synced', { timeout: 15_000 });
      const box = (await page.getByTestId('analog').boundingBox())!;
      expect(box.width).toBeLessThanOrEqual(w);
      expect(box.height).toBeLessThanOrEqual(h);
      await expectNoHorizontalScroll(page);
      await shot(page, `kiosk-analog-${w}`);
    });
  });
}

test.describe('header at 390 px', () => {
  test.use({ viewport: { width: 390, height: 844 }, colorScheme: 'dark' });
  test('one row with a Menu button that opens the nav and the theme switch', async ({ page }) => {
    await page.goto('/');
    const header = page.locator('header.topbar');
    const menu = page.getByTestId('menu-toggle');
    await expect(menu).toBeVisible();
    expect((await header.boundingBox())!.height).toBeLessThan(64);
    await expect(page.getByRole('navigation', { name: 'Main' })).toBeHidden();
    await menu.click();
    await expect(menu).toHaveAttribute('aria-expanded', 'true');
    const nav = page.getByRole('navigation', { name: 'Main' });
    await expect(nav).toBeVisible();
    for (const a of await nav.getByRole('link').all()) expect((await a.boundingBox())!.height).toBeGreaterThanOrEqual(44);
    await expect(page.getByRole('radio', { name: 'Light' })).toBeVisible();
    await nav.getByRole('link', { name: 'Compare' }).click();
    await expect(page).toHaveURL(/\/compare$/);
    await expect(nav).toBeHidden();
  });
});

test.describe('light theme at 390 px', () => {
  test.use({ viewport: { width: 390, height: 844 } });
  test.setTimeout(60_000);
  test('dashboard and the light analog dial', async ({ page }) => {
    await page.goto('/');
    await page.getByTestId('menu-toggle').click();
    await page.getByRole('radio', { name: 'Light' }).check();
    await page.getByTestId('menu-toggle').click();
    await expect(page.getByTestId('chart-offset').locator('canvas').first()).toBeVisible();
    await expectNoHorizontalScroll(page);
    await shot(page, 'dashboard-390-light');
    await page.goto('/compare');
    await expect(page.getByTestId('chart-overlay').locator('canvas').first()).toBeVisible();
    await expectNoHorizontalScroll(page);
    await shot(page, 'compare-390-light');
    await page.goto('/clock/analog?theme=light');
    await expect(page.getByTestId('analog')).toBeVisible();
    // After sync the hands are no longer dimmed, so the solid dark hands show.
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-state', 'synced', { timeout: 15_000 });
    await shot(page, 'kiosk-analog-390-light');
  });
});
