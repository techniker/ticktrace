import { expect, test } from '@playwright/test';

// Runs against the seeded stack (seed.sql): server 1 with SNMP, server 2 (the
// reference) without. Expected numbers are derived from the fixture.

const LABELS: Record<string, string> = {
  refused: 'refused',
  unreachable: 'unreachable',
  unsynchronized: 'unsynchronized',
  rate_limited: 'rate-limited',
  refclock_degraded: 'refclock degraded',
  outside_limit: 'outside operator limit (policy)',
  synchronized: 'synchronized',
  disabled: 'disabled',
};

test.describe('server cards', () => {
  test('server 1 shows the compact card fields, device chips and, expanded, the key device facts', async ({ page }) => {
    await page.goto('/');
    const card = page.getByTestId('card-1');
    await expect(card).toBeVisible();
    await expect(card.getByTestId('label')).toHaveText('Meinberg LANTIME');
    // The public card does not show the server's address.
    await expect(card.getByTestId('host')).toHaveCount(0);
    await expect(card).not.toContainText('ntp1.e2e.invalid');
    // θ = 123456 ns, u = δ/2 = 600 µs → resolution 10 µs (two digits of u);
    // θ shows as 120 µs, so u is padded by 3.456 µs → 610 µs.
    await expect(card.getByTestId('theta')).toHaveText('+120 ± 610 µs');
    await expect(card.getByTestId('delay')).toHaveText('1.20 ms');
    await expect(card.getByTestId('rootdist')).toHaveText('15.3 µs');
    // LI is on the card only when it warns (the server page always shows it).
    await expect(card.getByTestId('li')).toHaveCount(0);
    await expect(card.getByTestId('stratum')).toHaveText('1');
    await expect(card.getByTestId('refid')).toHaveText('GPS — Global Position System');
    // Relative in the card head; the full UTC time is in the title.
    await expect(card.getByTestId('last-seen')).toHaveText(/^\d+ (s|min) ago$/);
    // Δ = 173456 ns ± 1 ms shows as 0.2 ms; u padded by 26.544 µs → 1.1 ms.
    await expect(card.getByTestId('delta')).toHaveText('Δ +0.2 ± 1.1 ms');
    await expect(card.getByTestId('delta-mode')).toHaveText('vs reference server');
    await expect(card.getByTestId('spark-theta').locator('canvas')).toBeVisible();
    await expect(card.getByTestId('spark-theta')).toHaveAttribute('data-kind', 'theta');
    // Range at the resolution of the largest u (610 µs → 10 µs), like θ.
    await expect(card.getByTestId('theta-caption')).toHaveText('θ ± u, last hour (UTC): +120 to +130 µs');

    const snmp = card.getByTestId('snmp');
    await expect(snmp).toBeVisible();
    // Compact: device status chips, text with every colour.
    await expect(snmp.getByTestId('rc-state')).toHaveText('GPS synchronized · gpsSync');
    await expect(snmp.getByTestId('rc-sats')).toHaveText('sats 9/12');
    await expect(snmp.getByTestId('ntp-state')).toHaveText('NTP synchronized');
    await expect(snmp.getByTestId('refclock-offset')).toHaveText('−3 µs');
    await expect(snmp.getByTestId('reqrate')).toHaveText(/^1\d(\.\d+)? req\/s$/);
    await expect(snmp.getByTestId('alarm-count')).toHaveText('1 alarm');
    // At most three metric chips: the rest is in the device section, and a "+1" chip leads to the server page.
    await expect(snmp.getByRole('link', { name: '+1' })).toHaveAttribute('href', '/server/1');
    // The device section is collapsed until opened.
    await expect(snmp.getByTestId('temp')).toBeHidden();
    await expect(snmp.getByTestId('clients')).toHaveCount(0);
    await snmp.getByTestId('device-toggle').click();
    await expect(snmp.getByTestId('clients')).toHaveText('42');
    await expect(snmp.getByTestId('refclock-1')).toContainText('GPS');
    await expect(snmp.getByTestId('refclock-1')).toContainText('GPS180');
    await expect(snmp.getByTestId('rc-usage')).toHaveText('primary');
    await expect(snmp.getByTestId('rc-dop')).toHaveText('0.8 / 1.4');
    await expect(snmp.getByTestId('temp')).toHaveText('38 °C');
    await expect(snmp.getByTestId('psu')).toHaveText('1 up, 2 up');
    await expect(snmp.getByTestId('links')).toHaveText('1 up');
    const alarms = snmp.getByTestId('alarm');
    // External event 25 is filtered out; only alarms the MIB defines are listed.
    await expect(alarms).toHaveCount(1);
    await expect(alarms.nth(0)).toContainText('79 · SyncMon alert');
    await expect(alarms.nth(0)).toHaveAttribute('title', 'SyncMon Alert occurs.');
    // Key facts only; the full view is the server page.
    await expect(card.getByTestId('card-details')).toHaveAttribute('href', '/server/1');
    await expect(snmp.getByTestId('reqrate-detail')).toHaveCount(0);
    // The open state survives a reload.
    await page.reload();
    await expect(page.getByTestId('card-1').getByTestId('temp')).toBeVisible();

    // Hidden by the target (hide_identifiers, hide_position): absent from
    // the API and from the page.
    const api = await (await page.request.get('/api/v1/servers/1/snmp')).json();
    expect(api.snapshot.device?.serial).toBeUndefined();
    expect(api.snapshot.refclocks[0].position).toBeUndefined();
    await expect(page.getByText('SN-E2E-0001')).toHaveCount(0);
    await expect(page.getByText('52.1234 N')).toHaveCount(0);
  });

  test('server 2 has no SNMP block', async ({ page }) => {
    await page.goto('/');
    const card = page.getByTestId('card-2');
    await expect(card.getByTestId('theta')).toHaveText('−50 ± 400 µs');
    await expect(card.getByTestId('refid')).toHaveText('192.0.2.1');
    await expect(card.getByTestId('rootdist')).toHaveText('520 µs');
    await expect(card.getByTestId('delta')).toHaveText('Δ — this is the reference server');
    await expect(card.getByTestId('snmp')).toHaveCount(0);
  });

  test('status labels equal the API state', async ({ page }) => {
    await page.goto('/');
    for (const id of [1, 2]) {
      const st = await (await page.request.get(`/api/v1/servers/${id}/status`)).json();
      const badge = page.getByTestId(`card-${id}`).getByTestId('status');
      await expect(badge.getByTestId('status-label')).toHaveText(LABELS[st.state]);
      await expect(badge).toHaveAttribute('data-state', st.state);
    }
    await expect(page.getByTestId('card-2').getByTestId('status-label')).toHaveText(
      'outside operator limit (policy)',
    );
    await expect(page.getByTestId('card-1').getByTestId('within')).toHaveText(
      'within uncertainty of limit: |Δ| vs reference server',
    );
  });

  test('θ chart gaps are not bridged', async ({ page }) => {
    await page.goto('/');
    await expect(page.getByTestId('card-1').getByTestId('spark-theta')).toHaveAttribute('data-gaps', '1');
    await expect(page.getByTestId('card-2').getByTestId('spark-theta')).toHaveAttribute('data-gaps', '0');
    await expect(page.getByTestId('card-1').getByTestId('spark-theta')).toHaveAttribute('data-breaks', 'true');
  });

  test('cards are one column below 720 px and side by side on desktop', async ({ page }) => {
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto('/');
    const x = async (id: number) => (await page.getByTestId(`card-${id}`).boundingBox())!.x;
    await expect(page.getByTestId('card-2')).toBeVisible();
    expect(await x(1)).not.toBe(await x(2));
    await page.setViewportSize({ width: 400, height: 900 });
    await expect.poll(async () => (await x(1)) === (await x(2))).toBe(true);
  });
});

// A microSync (MEINBERG-OS) snapshot, as the API serves it with identifiers
// hidden. The page gets it for server 1 in place of the seeded LANTIME one;
// the refclock offset series comes from the real metrics endpoint.
const MBGOS_SNAPSHOT = {
  profile: 'mbgos',
  at_ns: '1',
  device: {},
  refclocks: [{ index: 1, model: 'GNS183', family: 'gnss', active_family: 'gnss', state: 'normalOperation', sats_good: 25, sats_in_view: 33 }],
  ntp: { state: 'sync', stratum: 1, refclock_offset_ns: -3000, refclock_index: 1 },
  psu: [
    { index: 1, status: 'Power OK' },
    { index: 2, status: 'Power OK' },
  ],
  links: [
    { index: 3, name: 'lan0', state: 'up' },
    { index: 4, name: 'lan1', state: 'down' },
  ],
  sysref: { master_ref: 'GNSS1 (CLK1)', accuracy: 6, variance: 13563, sys_sync: 'synchronized' },
  ptp: [
    {
      index: 1, running: 'yes', interface: 'lan2:0', port_state: 'disabled', clock_class: 6,
      clock_accuracy: 'accurateTo100ns', utc_offset_s: 37, utc_offset_valid: 'yes', time_traceable: 'yes',
      frequency_traceable: 'yes', time_source: 'gps', unicast_slaves: 0,
    },
  ],
  load_avg: ['0.18', '0.19', '0.23'],
  cpu_load_pct: [11, 12],
};

test('a microSync card shows its system reference, PTP, power, load, links and refclock offset', async ({ page }) => {
  // The MEINBERG-OS refclock offset metric is on the public allowlist; its delay is not.
  const ok = await page.request.get('/api/v1/servers/1/snmp/metrics?key=mbgOsNtpRefclkOffset&idx=1');
  expect(ok.status()).toBe(200);
  expect((await ok.json()).points).toHaveLength(10);
  expect((await page.request.get('/api/v1/servers/1/snmp/metrics?key=mbgOsNtpRefclkDelay&idx=1')).status()).toBe(404);

  await page.route('**/api/v1/servers/1/snmp', async (route) => {
    const real = await (await route.fetch()).json();
    await route.fulfill({ json: { ...real, profile: 'mbgos', alarm_list: null, snapshot: MBGOS_SNAPSHOT } });
  });
  await page.setViewportSize({ width: 400, height: 900 });
  await page.goto('/');
  const snmp = page.getByTestId('card-1').getByTestId('snmp');
  await expect(snmp.getByTestId('ptp-state')).toHaveText('PTP lan2:0 disabled');
  // GNSS from the device's IsGnss flag; state 4 reads as normal operation; both chips green.
  await expect(snmp.getByTestId('rc-state')).toContainText('GNSS');
  await expect(snmp.getByTestId('rc-state')).toContainText('normalOperation');
  await expect(snmp.getByTestId('rc-state')).toHaveClass(/tone-ok/);
  await expect(snmp.getByTestId('ntp-state')).toHaveClass(/tone-ok/);
  await expect(snmp.getByTestId('refclock-offset')).toHaveText('−3 µs');
  if ((await snmp.getByTestId('device-toggle').getAttribute('aria-expanded')) !== 'true') {
    await snmp.getByTestId('device-toggle').click();
  }
  // Load average with slashes, as everywhere.
  await expect(snmp.getByTestId('load-avg')).toHaveText('0.18 / 0.19 / 0.23');
  await expect(snmp.getByTestId('sysref-ref')).toHaveText('GNSS1 (CLK1)');
  await expect(snmp.getByTestId('sysref-sync')).toHaveText('synchronized');
  await expect(snmp.getByTestId('psu')).toHaveText('1 Power OK, 2 Power OK');
  await expect(snmp.getByTestId('links')).toHaveText('lan0 up, lan1 down');
  // Mobile: the card does not scroll sideways.
  const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);

  // The server page has the full device view, open without a click, and its
  // chart reads the same MEINBERG-OS series.
  await page.goto('/server/1');
  const dev = page.getByTestId('device-panel');
  await expect(dev.getByTestId('ptp-state')).toHaveText('PTP lan2:0 disabled');
  await expect(dev.getByTestId('load-avg')).toHaveText('0.18 / 0.19 / 0.23');
  const det = page.getByTestId('device-details');
  await expect(det.getByTestId('sysref-ref')).toHaveText('GNSS1 (CLK1)');
  await expect(det.getByTestId('sysref-accuracy')).toHaveText('6');
  await expect(det.getByTestId('sysref-variance')).toHaveText('13563');
  await expect(det.getByTestId('sysref-sync')).toHaveText('synchronized');
  await expect(det.getByTestId('ptp-accuracy')).toHaveText('within 100 ns');
  await expect(det.getByTestId('ptp-source')).toHaveText('GNSS (GPS)');
  await expect(det.getByTestId('psu')).toHaveText('1 Power OK, 2 Power OK');
  await expect(det.getByTestId('cpu-load')).toHaveText('11 %, 12 %');
  await expect(page.getByTestId('chart-refclock').getByTestId('chart-caption')).toContainText('10 values');
  expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(0);
});

test('no public response names a server address', async ({ request }) => {
  const paths = [
    '/api/v1/servers',
    '/api/v1/servers/1/samples',
    '/api/v1/servers/1/samples/agg?bucket=1m',
    '/api/v1/servers/1/snmp',
    '/api/v1/servers/1/reqrate',
    '/api/v1/servers/1/comparison',
    '/api/v1/servers/1/comparison/agg?bucket=1m',
    '/api/v1/servers/1/status',
    '/api/v1/servers/1/stats?series=offset&stat=oadev',
    '/api/v1/comparison/matrix',
    '/api/v1/dashboard',
    '/api/v1/config',
    '/api/v1/graphs',
    '/api/v1/health/measurement',
    '/healthz',
    '/',
    '/server/1',
  ];
  for (const p of paths) {
    const body = await (await request.get(p)).text();
    expect(body, p).not.toContain('ntp1.e2e.invalid');
  }
  const servers = await (await request.get('/api/v1/servers')).json();
  for (const s of servers) {
    expect(s).not.toHaveProperty('host');
    expect(s).not.toHaveProperty('port');
  }
});

test.describe('honest failures', () => {
  test('the e2e instance says monitoring is disabled', async ({ page }) => {
    await page.goto('/');
    await expect(page.getByTestId('monitor-banner')).toContainText('Monitoring is disabled on this instance');
    const cfg = await (await page.request.get('/api/v1/config')).json();
    expect(cfg.monitor).toBe('disabled');
    const hz = await (await page.request.get('/healthz')).json();
    expect(hz.monitor).toBe('disabled');
  });

  test('a failed samples request reads "unavailable", not "no sample"', async ({ page }) => {
    await page.route('**/api/v1/servers/1/samples', (r) => r.fulfill({ status: 500, json: { error: 'x' } }));
    await page.goto('/');
    const card = page.getByTestId('card-1');
    await expect(card.getByTestId('samples-unavailable')).toBeVisible();
    await expect(card.getByTestId('no-sample')).toHaveCount(0);
    await expect(card.getByTestId('card-refresh-note')).toContainText('samples');
  });

  test('a failed SNMP request does not silently drop the device block', async ({ page }) => {
    await page.route('**/api/v1/servers/1/snmp', (r) => r.fulfill({ status: 500, json: { error: 'x' } }));
    await page.goto('/');
    await expect(page.getByTestId('card-1').getByTestId('snmp-unavailable')).toBeVisible();
  });

  test('a refresh failure after the first load keeps the cards and shows a note', async ({ page }) => {
    await page.clock.install();
    await page.goto('/');
    await expect(page.getByTestId('card-1').getByTestId('theta')).toBeVisible();
    await expect(page.getByTestId('refresh-note')).toHaveCount(0);
    await page.route('**/api/v1/servers', (r) => r.fulfill({ status: 503, json: { error: 'x' } }));
    await page.clock.fastForward(65_000);
    await expect(page.getByTestId('refresh-note')).toHaveText(
      /^Data could not be refreshed \(as of \d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC\)\.$/,
    );
    await expect(page.getByTestId('card-1').getByTestId('theta')).toHaveText('+120 ± 610 µs');
  });
});

test.describe('dashboard content', () => {
  test('links and text render as HTML, with no raw HTML', async ({ page }) => {
    await page.goto('/');
    const content = page.getByTestId('content');
    await expect(content.getByRole('link', { name: 'Operator status page' })).toHaveAttribute(
      'href',
      'https://status.e2e.invalid/',
    );
    await expect(content.getByRole('heading', { name: 'About this monitor' })).toBeVisible();
    await expect(content.locator('strong')).toHaveText('operated');
    await expect(content.locator('li')).toHaveCount(2 + 2); // two links, two list items
    await expect(content.locator('script')).toHaveCount(0);
    await expect(content.locator('span.raw')).toHaveCount(0);
    const text = await content.innerText();
    expect(text).not.toContain('<');
    expect(text).not.toContain('&lt;');
    expect(await page.evaluate(() => (window as unknown as { __pwned?: number }).__pwned)).toBeUndefined();
  });
});

test.describe('server detail page', () => {
  test('shows the status with reason and the 7-day timeline', async ({ page }) => {
    await page.goto('/server/2');
    await expect(page.getByTestId('live-panel').getByTestId('theta')).toHaveText('−50 ± 400 µs');
    await expect(page.getByTestId('live-panel').getByTestId('li')).toHaveText('0 (no warning)');
    // The status badge is in the page head, its reason and times in the Status panel.
    await expect(page.getByTestId('page-head').getByTestId('status-label')).toHaveText('outside operator limit (policy)');
    const st = page.getByTestId('status-detail');
    await expect(st.getByTestId('reason')).toHaveText('δ above limit');
    await expect(st.getByTestId('since')).toHaveText(/^since \d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC/);
    const entries = page.getByTestId('timeline-entry');
    await expect(entries).toHaveCount(2);
    await expect(entries.nth(0)).toContainText('synchronized');
    await expect(entries.nth(1)).toContainText('outside operator limit (policy)');
    await expect(entries.nth(1)).toContainText('δ above limit');
    await expect(page.getByTestId('timeline-bar').locator('[data-state]')).toHaveCount(3); // unknown, then two states
  });

  test('the device panel is open without a click and its values stay readable', async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto('/server/1');
    const det = page.getByTestId('device-details');
    await expect(page.getByTestId('device-panel').getByTestId('device-status')).toBeVisible();
    await expect(det.getByTestId('temp')).toBeVisible();
    await expect(page.getByTestId('device-toggle')).toHaveCount(0);
    // Values are not wrapped letter by letter: one line each.
    for (const id of ['rc-usage', 'temp']) {
      const box = await det.getByTestId(id).boundingBox();
      expect(box!.height, id).toBeLessThan(30);
    }
    const chip = await det.getByTestId('psu').locator('.chip').first().boundingBox();
    expect(chip!.height, 'psu chip').toBeLessThan(30);
    await expect(page.getByTestId('live-panel').getByTestId('last-seen')).toContainText('UTC');
  });

  test('a stale status is marked', async ({ page }) => {
    await page.route('**/api/v1/servers/1/status', async (route) => {
      const res = await route.fetch();
      const body = await res.json();
      await route.fulfill({ json: { ...body, stale: true } });
    });
    await page.goto('/server/1');
    await expect(page.getByTestId('page-head').getByTestId('stale')).toHaveText('stale');
  });

  test('an unknown server says so', async ({ page }) => {
    await page.goto('/server/999');
    await expect(page.getByText('No public server with id 999.')).toBeVisible();
  });
});
