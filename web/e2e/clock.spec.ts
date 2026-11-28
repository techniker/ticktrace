import { expect, test, type Page } from '@playwright/test';
import { withFreshHostClock } from './helpers';

// Dashboard config served instead of the real one, so each test controls the
// faces, modes and colours. Time sync is either the real server or a mocked
// WebSocket with a known offset.
const BASE = {
  site_title: 'TickTrace',
  faces_enabled: ['digital', 'analog', 'led'],
  default_face: 'digital',
  analog_mode: 'sweep',
  led_color: 'red',
  beep: { short_hz: 1000, short_ms: 100, long_hz: 1000, long_ms: 500 },
  display_tz: null,
  host_clock: { available: true, synced: true, maxerror_us: 12 },
  links: [],
  texts: [],
};

async function config(page: Page, over: Record<string, unknown> = {}) {
  await page.route('**/api/v1/dashboard', (r) => r.fulfill({ json: withFreshHostClock({ ...BASE, ...over }) }));
}

/** A time server whose clock runs offsetMs ahead of the browser's; null never answers. */
async function mockSync(page: Page, offsetMs: number | null) {
  await page.routeWebSocket(/\/api\/v1\/time\/ws$/, (ws) => {
    ws.onMessage((m) => {
      if (offsetMs === null) return;
      const { i } = JSON.parse(String(m));
      const ns = (BigInt(Date.now() + offsetMs) * 1_000_000n).toString();
      ws.send(JSON.stringify({ i, t2: ns, t3: ns }));
    });
  });
}

const angle = (t: string | null) => Number(/rotate\(([-\d.e]+)/.exec(t ?? '')?.[1]);

test.describe('dashboard hero', () => {
  test('synchronises against the server and shows the full readout', async ({ page }) => {
    await page.goto('/');
    const clock = page.getByTestId('clock');
    await expect(clock).toHaveAttribute('data-state', 'synced', { timeout: 15_000 });
    await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d\.\d{3}$/);
    await expect(page.getByTestId('bound')).toHaveText(/^±\d+(\.\d)? ms$/);
    await expect(page.getByTestId('zone')).toHaveText('UTC');
    await expect(page.getByTestId('date-line')).toHaveText(
      /^(Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday) · \d{4}-\d\d-\d\d \(ISO week \d{1,2}, day \d{1,3}\)$/,
    );
    // No ms on the local line: the ms digits (with their ±) are on the UTC readout only.
    await expect(page.getByTestId('local-line')).toHaveText(/^Local \d\d:\d\d:\d\d [^.]+$/);
    const px = (id: string) =>
      page.getByTestId(id).evaluate((e) => Number.parseFloat(getComputedStyle(e).fontSize));
    expect(await px('local-line')).toBeLessThan(await px('date-line'));
    await expect(page.getByTestId('device-line')).toHaveText(/^Your device: offset [+−]\d+\.\d ms ± \d+(\.\d)? ms$/);
    await expect(page.getByTestId('device-line')).toHaveAttribute('title', /positive means your device is ahead/);
    await expect(page.getByTestId('statement')).toHaveText(
      /^Clock shows the monitor host's time, corrected for your network link \(±\d+(\.\d)? ms\)$/,
    );
    await expect(page.getByTestId('bargraph').locator('.seg')).toHaveCount(60);
  });

  test('the device offset has the documented sign: a device behind the server is negative', async ({ page }) => {
    await config(page);
    await mockSync(page, 250); // server 250 ms ahead → device 250 ms behind
    await page.goto('/');
    await expect(page.getByTestId('clock')).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    await expect(page.getByTestId('device-line')).toHaveText(/^Your device: offset −2(4\d|5\d)\.\d ms ± .*$/);
  });

  test('while not yet synchronised it shows dimmed device time without ms or bound', async ({ page }) => {
    await config(page);
    await mockSync(page, null);
    await page.goto('/');
    const clock = page.getByTestId('clock');
    await expect(clock).toHaveAttribute('data-state', 'syncing');
    await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d$/);
    await expect(page.getByTestId('bound')).toHaveCount(0);
    await expect(page.getByTestId('sync-status')).toHaveText(/synchronising… · device time, not yet corrected/);
    await expect(page.getByTestId('device-line')).toHaveText('Your device: offset —');
    await expect(page.getByTestId('statement')).toHaveText(/^Clock shows the monitor host's time, corrected for your network link/);
  });

  test('the dashboard never shows a host clock warning, even when the host clock reports unsynchronised', async ({
    page,
  }) => {
    await config(page, { host_clock: { available: true, synced: false, maxerror_us: null } });
    await page.goto('/');
    await expect(page.getByTestId('statement')).toBeVisible();
    await expect(page.getByTestId('host-warning')).toHaveCount(0);
    await expect(page.getByText('not synchronised')).toHaveCount(0);
    await page.goto('/clock/digital');
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-face', 'digital');
    await expect(page.getByTestId('statement')).toHaveCount(0);
    await expect(page.getByTestId('host-warning')).toHaveCount(0);
  });

  test('the minute beep is off by default and one click toggles it', async ({ page }) => {
    await config(page);
    await mockSync(page, 0);
    await page.goto('/');
    const b = page.getByTestId('beep-toggle');
    await expect(b).toHaveText('Beep off');
    await expect(b).toHaveAttribute('aria-pressed', 'false');
    await expect(page.getByTestId('beep-latency')).toHaveCount(0);
    await b.click();
    await expect(b).toHaveAttribute('aria-pressed', 'true');
    await expect(b).toHaveText('Beep on');
    await expect(page.getByTestId('beep-latency')).toHaveText(/^audio latency (compensated \((output timestamp|outputLatency)\)|uncompensated)$/);
    await b.click();
    await expect(b).toHaveAttribute('aria-pressed', 'false');
    await expect(page.getByTestId('beep-latency')).toHaveCount(0);
  });

  test('offers only the enabled faces, starts on the default and switches', async ({ page }) => {
    await config(page, { faces_enabled: ['digital', 'analog'], default_face: 'analog' });
    await page.goto('/');
    const sw = page.getByRole('group', { name: 'Clock face' });
    await expect(sw.getByRole('button')).toHaveText(['Digital', 'Analog']);
    await expect(page.getByTestId('clock')).toHaveAttribute('data-face', 'analog');
    await expect(page.getByTestId('analog')).toBeVisible();
    await sw.getByRole('button', { name: 'Digital' }).click();
    await expect(page.getByTestId('clock')).toHaveAttribute('data-face', 'digital');
    await expect(page.getByTestId('readout')).toBeVisible();
  });

  test('every hero face shows UTC, labelled UTC; the local line keeps the display zone', async ({ page }) => {
    await config(page, { display_tz: 'Asia/Tokyo' });
    await mockSync(page, 0);
    await page.goto('/');
    await expect(page.getByTestId('clock')).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    await expect(page.getByTestId('local-line')).toHaveText(/ UTC\+09:00$/);
    const utc = new Intl.DateTimeFormat('en-GB', { timeZone: 'UTC', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
    const sw = page.getByRole('group', { name: 'Clock face' });

    await sw.getByRole('button', { name: 'Analog' }).click();
    await expect(page.getByTestId('analog').locator('.inner-zone')).toHaveText('UTC');
    const inner = (await page.getByTestId('inner-readout').textContent())!.slice(0, 5);
    expect([utc.format(Date.now() - 1000), utc.format(Date.now())]).toContain(inner);

    await sw.getByRole('button', { name: 'LED' }).click();
    await expect(page.locator('.led figcaption')).toHaveText('UTC');
    const aria = (await page.getByTestId('led').textContent())!.slice(0, 5);
    expect([utc.format(Date.now() - 1000), utc.format(Date.now())]).toContain(aria);
  });

  test('stacks below 720 px', async ({ page }) => {
    await config(page);
    await page.setViewportSize({ width: 400, height: 800 });
    await page.goto('/');
    const face = await page.getByTestId('face-area').boundingBox();
    const sw = await page.getByRole('group', { name: 'Clock face' }).boundingBox();
    expect(sw!.y).toBeGreaterThanOrEqual(face!.y + face!.height - 1);
    const width = await page.evaluate(() => document.documentElement.scrollWidth);
    expect(width).toBeLessThanOrEqual(400);
  });
});

test.describe('analog face', () => {
  async function secondAngles(page: Page, n: number) {
    const hand = page.getByTestId('second-hand');
    const out: number[] = [];
    for (let k = 0; k < n; k++) {
      out.push(angle(await hand.getAttribute('transform')));
      await page.waitForTimeout(37);
    }
    return out;
  }

  test('sweeps smoothly by default', async ({ page }) => {
    await config(page);
    await mockSync(page, 0);
    await page.goto('/clock/analog');
    await expect(page.getByTestId('analog')).toHaveAttribute('data-mode', 'sweep');
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    const a = await secondAngles(page, 30);
    expect(a.some((x) => Math.abs(x / 6 - Math.round(x / 6)) > 0.01)).toBe(true);
  });

  test('steps once per second when the config says step', async ({ page }) => {
    await config(page, { analog_mode: 'step' });
    await mockSync(page, 0);
    await page.goto('/clock/analog');
    await expect(page.getByTestId('analog')).toHaveAttribute('data-mode', 'step');
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    const a = await secondAngles(page, 30);
    for (const x of a) expect(Math.abs(x / 6 - Math.round(x / 6))).toBeLessThan(1e-9);
    expect(new Set(a).size).toBeGreaterThan(1); // it moved
  });

  test('has 60 ticks (12 bold), a needle seconds hand without a disc and a blue cap', async ({ page }) => {
    await config(page);
    await page.goto('/clock/analog');
    const svg = page.getByTestId('analog');
    await expect(svg.locator('.tick')).toHaveCount(60);
    await expect(svg.locator('.tick.bold')).toHaveCount(12);
    await expect(svg.getByTestId('second-hand').locator('circle')).toHaveCount(0);
    await expect(svg.getByTestId('cap')).toHaveCount(1);
    await expect(svg.getByTestId('inner-readout')).toHaveText(/\d\d:\d\d:\d\d/);
    // The readout plate lies above the hour and minute hands, below the seconds hand and cap.
    const order = await svg.evaluate((el) =>
      [...el.querySelectorAll('.hand, [data-testid="readout-plate"], [data-testid="second-hand"], [data-testid="cap"]')].map(
        (n) => n.getAttribute('data-testid') ?? 'hand',
      ),
    );
    expect(order).toEqual(['hand', 'hand', 'readout-plate', 'second-hand', 'cap']);
    // The plate never reaches the centre cap (r 3.6).
    const top = await svg.getByTestId('readout-plate').locator('rect').evaluate((r) => Number(r.getAttribute('y')));
    expect(top).toBeGreaterThan(3.6 + 10);
  });
});

test.describe('LED face', () => {
  async function markerPixel(page: Page) {
    return page.getByTestId('led').evaluate((c: HTMLCanvasElement) => {
      const k = c.width / 400; // logical 400 × 400, top quarter marker at (200, 10)
      const d = c.getContext('2d')!.getImageData(Math.round(200 * k), Math.round(10 * k), 1, 1).data;
      return [d[0], d[1], d[2]];
    });
  }

  for (const [color, rgb] of [
    ['red', [255, 59, 47]],
    ['amber', [255, 176, 0]],
    ['green', [57, 226, 106]],
  ] as const) {
    test(`draws in ${color} from the config`, async ({ page }) => {
      await config(page, { led_color: color });
      await page.goto('/clock/led');
      const led = page.getByTestId('led');
      await expect(led).toHaveAttribute('data-color', color);
      await expect.poll(() => markerPixel(page)).toEqual(rgb);
    });
  }
});

test.describe('kiosk route', () => {
  test('applies tz, seconds, theme and passes beep through', async ({ page }) => {
    await config(page, { display_tz: 'Europe/Berlin' });
    await mockSync(page, 0);
    await page.goto('/clock/digital?tz=Asia/Tokyo&seconds=off&theme=light&beep=1');
    const k = page.getByTestId('kiosk');
    await expect(k).toHaveAttribute('data-tz', 'Asia/Tokyo');
    await expect(k).toHaveAttribute('data-beep', 'true');
    await expect(k).toHaveAttribute('data-seconds', 'false');
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
    await expect(k).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d$/);
    await expect(page.getByTestId('zone')).toHaveText('UTC+09:00');
    // The readout is Tokyo time.
    const shown = await page.getByTestId('readout').textContent();
    const tokyo = new Intl.DateTimeFormat('en-GB', { timeZone: 'Asia/Tokyo', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
    const now = Date.now();
    expect([tokyo.format(now - 1000), tokyo.format(now)]).toContain(shown);
  });

  test('beep=1 shows a tap-to-enable control (audio needs a gesture); without it there is none', async ({ page }) => {
    await config(page);
    await mockSync(page, 0);
    await page.goto('/clock/digital?beep=1');
    const b = page.getByTestId('beep-toggle');
    await expect(b).toHaveText('Tap to enable beep');
    await expect(b).toHaveAttribute('aria-pressed', 'false');
    await b.click();
    await expect(b).toHaveAttribute('aria-pressed', 'true');
    await expect(b).toHaveText('Beep on');
    await page.goto('/clock/digital');
    await expect(page.getByTestId('kiosk')).toBeVisible();
    await expect(page.getByTestId('beep-toggle')).toHaveCount(0);
  });

  test('an invalid tz falls back to display_tz; defaults: seconds on, beep off, no theme', async ({ page }) => {
    await config(page, { display_tz: 'Europe/Berlin' });
    await mockSync(page, 0);
    await page.goto('/clock/digital?tz=Mars/Olympus');
    const k = page.getByTestId('kiosk');
    await expect(k).toHaveAttribute('data-tz', 'Europe/Berlin');
    await expect(k).toHaveAttribute('data-beep', 'false');
    await expect(k).toHaveAttribute('data-seconds', 'true');
    await expect(page.locator('html')).not.toHaveAttribute('data-theme', /.+/);
    await expect(k).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d\.\d{3}$/);
    await expect(page.getByTestId('zone')).toHaveText(/^CES?T \(UTC\+0[12]:00\)$/);
  });

  test('an unknown or disabled face falls back to the default face', async ({ page }) => {
    await config(page, { faces_enabled: ['digital', 'analog'], default_face: 'analog' });
    await page.goto('/clock/sbb');
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-face', 'analog');
    await page.goto('/clock/led');
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-face', 'analog');
    await expect(page.getByTestId('led')).toHaveCount(0);
  });

  test('seconds=off hides the analog seconds hand', async ({ page }) => {
    await config(page);
    await page.goto('/clock/analog?seconds=off');
    await expect(page.getByTestId('analog')).toBeVisible();
    await expect(page.getByTestId('second-hand')).toHaveCount(0);
  });

  test('reports discreetly that the wake lock is unavailable over plain http', async ({ page }) => {
    await config(page);
    await page.goto('/clock/digital');
    await expect(page.getByTestId('wakelock')).toHaveText(/wake lock/i);
  });
});

test.describe('full screen and short addresses', () => {
  for (const [w, h] of [
    [1440, 900],
    [390, 800],
  ]) {
    test(`the analog face is centred in its area at ${w}px`, async ({ page }) => {
      await page.setViewportSize({ width: w, height: h });
      await config(page, { default_face: 'analog' });
      await page.goto('/');
      const hero = (await page.getByTestId('clock').boundingBox())!;
      const area = (await page.getByTestId('face-area').boundingBox())!;
      const face = (await page.getByTestId('analog').boundingBox())!;
      const mid = (b: { x: number; width: number }) => b.x + b.width / 2;
      // Phones: one column, the face centred on the hero. Wider: the controls
      // column is beside the face, which is centred in its own area.
      if (w < 720) expect(Math.abs(mid(hero) - mid(face))).toBeLessThanOrEqual(2);
      expect(Math.abs(mid(area) - mid(face))).toBeLessThanOrEqual(2);
    });
  }

  test('clicking the face goes to the kiosk and requests full screen; the switch does not', async ({ page }) => {
    await page.addInitScript(() => {
      (window as unknown as { fsCalls: number }).fsCalls = 0;
      Element.prototype.requestFullscreen = () => {
        (window as unknown as { fsCalls: number }).fsCalls++;
        return Promise.resolve();
      };
    });
    await config(page, { default_face: 'analog' });
    await page.goto('/');
    await page.getByRole('button', { name: 'LED' }).click();
    await expect(page.getByTestId('clock')).toHaveAttribute('data-face', 'led');
    expect(new URL(page.url()).pathname).toBe('/');
    expect(await page.evaluate(() => (window as unknown as { fsCalls: number }).fsCalls)).toBe(0);
    await page.getByRole('button', { name: 'Show the clock full screen' }).click();
    await expect(page).toHaveURL(/\/clock\/led$/);
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-face', 'led');
    expect(await page.evaluate(() => (window as unknown as { fsCalls: number }).fsCalls)).toBe(1);
  });

  for (const f of ['analog', 'led', 'digital']) {
    test(`/${f} renders the kiosk face`, async ({ page }) => {
      await config(page);
      await page.goto(`/${f}?theme=dark`);
      await expect(page.getByTestId('kiosk')).toHaveAttribute('data-face', f);
    });
  }
});
