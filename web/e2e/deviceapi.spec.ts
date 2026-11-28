import { expect, test, type Page } from '@playwright/test';

// The device API (meinbergOS REST) data of server 3 (seed.sql): the card's
// chips and device details, the receiver section of the server page with
// the used satellite numbers, the skyplot and the C/N0 bars, at phone and
// desktop width. Identifiers and the position are stored but hidden (the
// server has no SNMP block, so both flags are off) and must appear nowhere.
// A route-mocked response checks that a private group simply disappears.

const SHOT_DIR = process.env.SHOT_DIR ?? 'screenshots';
const HIDDEN = ['fw-e2e-1.36', 'RCV-E2E-0001', 'SYS-E2E-0001', 'ANT-E2E-0001', '51.4321', '7.6543', 'e2e-position', 'ntp3.e2e.invalid', 'e2e-api-reader'];

async function expectNoHorizontalScroll(page: Page) {
  const o = await page.evaluate(() => ({ sw: document.documentElement.scrollWidth, cw: document.documentElement.clientWidth }));
  expect(o.sw, 'document must not scroll horizontally').toBeLessThanOrEqual(o.cw);
}

async function expectHiddenAbsent(page: Page) {
  const html = await page.content();
  for (const s of HIDDEN) expect(html, s).not.toContain(s);
}

test('the public API serves the device API snapshot without hidden fields', async ({ page }) => {
  const list = await (await page.request.get('/api/v1/servers')).json();
  expect(list.find((s: { id: number }) => s.id === 3).device_api).toBe(true);
  const r = await page.request.get('/api/v1/servers/3/device-api');
  expect(r.status()).toBe(200);
  const body = await r.text();
  for (const s of HIDDEN) expect(body, s).not.toContain(s);
  const api = JSON.parse(body);
  expect(api.stale).toBe(false);
  expect(api.snapshot.receiver.operation_mode).toBe('NORMAL OPERATION');
  expect(api.snapshot.identifiers).toBeUndefined();
  expect(api.snapshot.position).toBeUndefined();
  const m = await (await page.request.get('/api/v1/servers/3/device-api/metrics?key=sats_used')).json();
  expect(m.series.map((s: { idx: string }) => s.idx).sort()).toEqual(['beidou', 'galileo', 'glonass', 'gps', 'total']);
  expect((await page.request.get('/api/v1/servers/3/device-api/metrics?key=cpu_pct')).status()).toBe(404);
  expect((await page.request.get('/api/v1/servers/2/device-api')).status()).toBe(404);
});

for (const { w, h } of [
  { w: 400, h: 860 },
  { w: 1440, h: 900 },
]) {
  test.describe(`at ${w} px`, () => {
    test.use({ viewport: { width: w, height: h }, colorScheme: 'dark' });

    test('card: chips, device details and charts', async ({ page }) => {
      await page.goto('/');
      const card = page.getByTestId('card-3');
      const dev = card.getByTestId('snmp');
      await expect(dev.getByTestId('api-antenna')).toHaveText(/antenna OK · 1\.5 °C/);
      await expect(dev.getByTestId('api-sats')).toContainText('21/33');
      await expect(dev.getByTestId('api-quality')).toHaveText('100 ns');
      await expect(dev.getByTestId('api-psu')).toContainText('PSU 2/2 OK');
      await expect(dev.getByTestId('api-cpu')).toHaveText('CPU 9 % · RAM 41 %');
      const toggle = dev.getByTestId('device-toggle');
      await expect(toggle).toContainText('Device details (API)');
      if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click();
      await expect(dev.getByTestId('api-opmode')).toHaveText('NORMAL OPERATION');
      await expect(dev.getByTestId('api-sys-gps')).toContainText('6/11');
      await expect(card.getByTestId('card-details')).toHaveAttribute('href', '/server/3');
      await expect(dev.getByTestId('api-firmware')).toHaveCount(0);
      await expect(dev.getByTestId('api-position')).toHaveCount(0);
      await expectHiddenAbsent(page);
      await expectNoHorizontalScroll(page);
      await page.waitForTimeout(300);
      await page.screenshot({ path: `${SHOT_DIR}/deviceapi-card-${w}.png`, fullPage: true });
    });

    test('server page: receiver section with used satellites and skyplot', async ({ page }) => {
      await page.goto('/server/3');
      const rcv = page.getByTestId('receiver-panel');
      await expect(rcv).toBeVisible();
      await expect(rcv.getByTestId('rcv-opmode')).toHaveText('NORMAL OPERATION');
      await expect(rcv.getByTestId('rcv-clock')).toHaveText('LOCKED');
      const gps = rcv.getByTestId('rcv-system-gps');
      await expect(gps.getByTestId('rcv-count')).toHaveText('6 used / 11 in view');
      await expect(gps.getByTestId('rcv-ids').locator('li')).toHaveText(['1', '2', '8', '10', '27', '32']);
      await expect(rcv.getByTestId('rcv-system-beidou').getByTestId('rcv-ids')).toHaveCount(0);
      const sky = rcv.getByTestId('skyplot');
      await expect(sky).toBeVisible();
      await expect(sky.getByTestId('sky-sat')).toHaveCount(8);
      await expect(sky.locator('[data-sat="G14"]')).toHaveAttribute('data-locked', 'false');
      await expect(rcv.getByTestId('cn0-bars').getByTestId('cn0-bar')).toHaveCount(8);
      await expect(rcv.getByTestId('rcv-chart-cn0').locator('canvas').first()).toBeVisible();
      await expect(rcv.getByTestId('rcv-antenna-supply')).toHaveText('4.324 V · 28.52 mA');
      await expect(rcv.getByTestId('rcv-chart-temp').locator('canvas').first()).toBeVisible();
      await expect(rcv.getByTestId('rcv-chart-sats').locator('canvas').first()).toBeVisible();
      // The cursor shows the time and a value on the receiver charts.
      const cn0 = rcv.getByTestId('rcv-chart-cn0');
      const over = (await cn0.locator('.u-over').boundingBox())!;
      // hover scrolls the chart into view first.
      await cn0.locator('.u-over').hover({ position: { x: over.width * 0.6, y: over.height / 2 } });
      const tip = cn0.getByTestId('chart-tooltip');
      await expect(tip).toBeVisible();
      await expect(tip.locator('.tt-time')).toHaveText(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC$/);
      await expect(tip.locator('.tt-value').filter({ hasText: /\d dB-Hz$/ }).first()).toBeVisible();
      await page.mouse.move(0, 0);
      // The API's system data is in the device panel's System block.
      await expect(page.getByTestId('device-details').getByTestId('api-psu-detail')).toHaveText('1 Power OK, 2 Power OK');
      await expect(page.getByTestId('device-panel').getByTestId('api-sats')).toContainText('21/33');
      // The skyplot fits the width and keeps its square shape.
      const box = (await sky.locator('svg').first().boundingBox())!;
      expect(Math.abs(box.width - box.height)).toBeLessThan(2);
      expect(box.width).toBeLessThanOrEqual(w);
      await expectHiddenAbsent(page);
      await expectNoHorizontalScroll(page);
      await page.waitForTimeout(300);
      await page.screenshot({ path: `${SHOT_DIR}/deviceapi-server-${w}.png`, fullPage: true });
    });
  });
}

test('a private group is gone from the response, and from the page', async ({ page }) => {
  await page.route('**/api/v1/servers/3/device-api', async (route) => {
    const res = await route.fetch();
    const j = await res.json();
    delete j.snapshot.skyplot; // as the server sends it with the skyplot private
    delete j.snapshot.antenna;
    await route.fulfill({ response: res, json: j });
  });
  await page.goto('/server/3');
  const rcv = page.getByTestId('receiver-panel');
  await expect(rcv.getByTestId('rcv-opmode')).toBeVisible();
  await expect(rcv.getByTestId('skyplot')).toHaveCount(0);
  await expect(rcv.getByTestId('rcv-antenna')).toHaveCount(0);
  await expect(page.getByTestId('device-panel').getByTestId('api-antenna')).toHaveCount(0);
});

test('stale device API data is left out', async ({ page }) => {
  await page.route('**/api/v1/servers/3/device-api', async (route) => {
    const res = await route.fetch();
    const j = await res.json();
    j.stale = true;
    await route.fulfill({ response: res, json: j });
  });
  await page.goto('/server/3');
  await expect(page.getByTestId('live-panel').getByTestId('theta')).toBeVisible();
  await expect(page.getByTestId('receiver-panel')).toHaveCount(0);
  await expect(page.getByTestId('device-panel')).toHaveCount(0);
  await page.goto('/');
  await expect(page.getByTestId('card-3').getByTestId('theta')).toBeVisible();
  await expect(page.getByTestId('card-3').getByTestId('snmp')).toHaveCount(0);
});
