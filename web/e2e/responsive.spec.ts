import { expect, test, type Page } from '@playwright/test';

// Responsive layout against the seeded stack: below 720 px the hero stacks
// and cards, graph panels and the server layout go to one column; at no
// width does the document scroll sideways (tables and charts scroll inside
// their own container). Screenshots go to SHOT_DIR (compose mounts it).

const SHOT_DIR = process.env.SHOT_DIR ?? 'screenshots';
const WIDTHS = [
  { w: 390, h: 844 },
  { w: 1440, h: 900 },
];

async function columns(page: Page, testid: string): Promise<number> {
  return page.getByTestId(testid).evaluate((el) => getComputedStyle(el).gridTemplateColumns.trim().split(/\s+/).length);
}

async function expectNoHorizontalScroll(page: Page) {
  const o = await page.evaluate(() => ({
    sw: document.documentElement.scrollWidth,
    cw: document.documentElement.clientWidth,
  }));
  expect(o.sw, 'document must not scroll horizontally').toBeLessThanOrEqual(o.cw);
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
      expect(await columns(page, 'cards')).toBe(narrow ? 1 : 2);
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
      await shot(page, `dashboard-${w}`);
    });

    test('server page', async ({ page }) => {
      await page.goto('/server/1');
      await expect(page.getByTestId('status-detail')).toBeVisible();
      await expect(page.getByTestId('chart-offset').locator('canvas').first()).toBeVisible();
      expect(await columns(page, 'server-layout')).toBe(narrow ? 1 : 2);
      expect(await columns(page, 'graph-grid')).toBe(narrow ? 1 : 2);
      await expectNoHorizontalScroll(page);
      await shot(page, `server-${w}`);
    });

    test('compare', async ({ page }) => {
      await page.goto('/compare');
      await expect(page.getByTestId('chart-overlay').locator('canvas').first()).toBeVisible();
      await expect(page.getByTestId('matrix')).toBeVisible();
      await expectNoHorizontalScroll(page);
      await shot(page, `compare-${w}`);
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

test.describe('light theme at 390 px', () => {
  test.use({ viewport: { width: 390, height: 844 } });
  test.setTimeout(60_000);
  test('dashboard and the light analog dial', async ({ page }) => {
    await page.goto('/');
    await page.getByRole('radio', { name: 'Light' }).check();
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
