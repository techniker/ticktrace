import { expect, test, type Page } from '@playwright/test';

// The signal environment of server 3 (seed.sql): the public endpoint, the
// panel on the server page at phone and desktop width, the warning chip on
// the dashboard card while an event is open, and a private group (the
// response as the server sends it then) taking the panel off the page. The
// admin side of the group (saving it, the endpoint answering 404) is in
// manage.spec.ts.

const HIDDEN = ['fw-e2e-1.36', 'RCV-E2E-0001', 'SYS-E2E-0001', 'ANT-E2E-0001', '51.4321', '7.6543', 'e2e-position', 'ntp3.e2e.invalid', 'e2e-api-reader'];

async function expectNoHorizontalScroll(page: Page) {
  const o = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }));
  expect(o.sw, 'document must not scroll horizontally').toBeLessThanOrEqual(o.cw);
}

test('the public endpoint serves the analysis without identifiers', async ({ page }) => {
  const r = await page.request.get('/api/v1/servers/3/gnss-env?window=7d');
  expect(r.status()).toBe(200);
  const body = await r.text();
  for (const s of HIDDEN) expect(body, s).not.toContain(s);
  const env = JSON.parse(body);
  expect(env.window).toBe('7d');
  expect(env.learning.ready).toBe(true);
  expect(env.active_event.title).toBe('Wideband interference suspected');
  expect(env.active_event.summary).toBe('C/N0 fell 8.4 dB on all signals for 6 observations');
  expect(env.events).toHaveLength(3);
  expect(env.hints.map((h: { key: string }) => h.key)).toEqual(['cn0_spread', 'elevation_cn0', 'position_jump', 'delta_step']);
  expect(env.sky.cells).toHaveLength(648);
  expect(env.timeline.bucket_s).toBe(600);
  expect((await page.request.get('/api/v1/servers/3/gnss-env?window=1y')).status()).toBe(400);
  expect((await page.request.get('/api/v1/servers/2/gnss-env')).status()).toBe(404);
  const m = await (await page.request.get('/api/v1/servers/3/device-api/metrics?key=gnss_interference_db')).json();
  expect(m.series.map((s: { idx: string }) => s.idx).sort()).toEqual(['b1', 'g1', 'l1']);
  expect((await page.request.get('/api/v1/servers/3/device-api/metrics?key=pos_lat_deg')).status()).toBe(404);
});

for (const { w, h } of [
  { w: 390, h: 844 },
  { w: 1440, h: 900 },
]) {
  test.describe(`at ${w} px`, () => {
    test.use({ viewport: { width: w, height: h }, colorScheme: 'dark' });

    test('server page: the signal environment panel', async ({ page }) => {
      await page.goto('/server/3');
      const env = page.getByTestId('signal-env');
      await expect(env).toBeVisible();
      await expect(env.getByTestId('sigenv-active')).toContainText('Wideband interference suspected');
      await expect(env.getByTestId('sigenv-group-l1')).toContainText('−8.0 dB · 6 sats');
      await expect(env.getByTestId('sigenv-group-b1')).toContainText('too few satellites');
      const map = env.getByTestId('sky-map');
      await expect(map.getByTestId('sky-cell')).toHaveCount(648);
      await expect(map.locator('[data-class="obstruction"]').first()).toBeVisible();
      // The map keeps its square shape inside the width.
      const box = (await map.locator('svg').boundingBox())!;
      expect(Math.abs(box.width - box.height)).toBeLessThan(2);
      expect(box.width).toBeLessThanOrEqual(w);
      // A cell tells its values when tapped.
      await map.locator('[data-class="obstruction"]').first().click();
      await expect(map.getByTestId('sky-map-readout')).toContainText('below clear sky');
      await expect(map.getByTestId('sky-map-readout')).toContainText('obstruction-like');
      await expect(env.getByTestId('sigenv-event')).toHaveCount(2);
      await expect(env.getByTestId('sigenv-hint')).toHaveCount(4);
      await expect(env.getByTestId('sigenv-worst-cells')).toContainText('12.5 dB');
      await expect(env.getByTestId('sigenv-coverage')).toContainText("from the unit's sky history");
      // The timeline with its cursor tooltip.
      const tl = env.getByTestId('sigenv-timeline');
      await expect(tl).toHaveAttribute('data-threshold', '-6');
      const over = (await tl.locator('.u-over').boundingBox())!;
      await tl.locator('.u-over').hover({ position: { x: over.width * 0.97, y: over.height / 2 } });
      const tip = tl.getByTestId('chart-tooltip');
      await expect(tip).toBeVisible();
      await expect(tip.locator('.tt-value').filter({ hasText: /dB$/ }).first()).toBeVisible();
      await page.mouse.move(0, 0);
      // The window selector: 44 px targets on phones; 7 days reloads.
      const seg = env.getByTestId('sigenv-window');
      if (w < 720) {
        for (const b of await seg.locator('button').all()) expect((await b.boundingBox())!.height).toBeGreaterThanOrEqual(44);
      }
      const reload = page.waitForResponse((r) => r.url().includes('/gnss-env?window=7d'));
      await seg.getByRole('button', { name: '7 days' }).click();
      expect((await reload).status()).toBe(200);
      await expect(env.getByTestId('sigenv-event')).toHaveCount(3);
      await expectNoHorizontalScroll(page);
    });

    test('dashboard card: a warning chip while an event is open', async ({ page }) => {
      await page.goto('/');
      const chip = page.getByTestId('card-3').getByTestId('api-signal-alert');
      await expect(chip).toHaveText('C/N0 −8.4 dB · all signals');
      await expect(chip).toHaveClass(/tone-warn/);
      await expectNoHorizontalScroll(page);
    });
  });
}

test('a private signal environment group: no panel, no chip', async ({ page }) => {
  // As the server answers with the group private: 404 like a server
  // without a source, and no alert in the snapshot.
  await page.route('**/api/v1/servers/3/gnss-env*', (route) => route.fulfill({ status: 404, json: { error: 'not found' } }));
  await page.route('**/api/v1/servers/3/device-api', async (route) => {
    const res = await route.fetch();
    const j = await res.json();
    delete j.signal_alert;
    await route.fulfill({ response: res, json: j });
  });
  await page.goto('/server/3');
  await expect(page.getByTestId('receiver-panel')).toBeVisible();
  await expect(page.getByTestId('signal-env')).toHaveCount(0);
  await page.goto('/');
  await expect(page.getByTestId('card-3').getByTestId('api-antenna')).toBeVisible();
  await expect(page.getByTestId('card-3').getByTestId('api-signal-alert')).toHaveCount(0);
});
