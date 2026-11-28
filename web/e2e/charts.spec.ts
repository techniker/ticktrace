import { expect, test, type Locator, type Page } from '@playwright/test';
import { watchCSP } from './helpers';

// Graphs against the seeded stack (seed.sql): server 1 (Meinberg, SNMP,
// 10-epoch gap in the last hour) and server 2 (the reference).

async function expectChart(chart: Locator) {
  await expect(chart).toBeVisible();
  await expect(chart.locator('canvas').first()).toBeVisible();
}

async function expectStability(scope: Locator) {
  const st = scope.getByTestId('chart-stability');
  await expect(st).toBeVisible();
  // Either the statistic with its labels or the honest empty state.
  await expect(st.getByTestId('stability-labels').or(st.getByTestId('stability-empty'))).toBeVisible();
  if (await st.getByTestId('stability-labels').isVisible()) {
    const text = await st.getByTestId('stability-labels').innerText();
    expect(text).toMatch(/N = \d+/);
    expect(text).toMatch(/τ0 = 64 s/);
    expect(text).toMatch(/CI 68\.3 %/);
  }
}

async function graphChecks(page: Page, section: Locator) {
  const offset = section.getByTestId('chart-offset');
  await expectChart(offset);
  await expect(offset.getByTestId('chart-caption')).toContainText('raw samples');
  // The seeded 10-minute outage breaks the line.
  await expect(offset.getByTestId('chart')).not.toHaveAttribute('data-gaps', '0');

  const delta = section.getByTestId('chart-delta');
  await expectChart(delta);
  await expect(delta.getByTestId('chart-caption')).toContainText('reference server');

  await expectChart(section.getByTestId('chart-reqrate'));
  await expect(section.getByTestId('chart-reqrate').getByTestId('chart-caption')).toContainText('req/s');
  await expectChart(section.getByTestId('chart-refclock'));
  await expect(section.getByTestId('chart-refclock').getByTestId('chart-caption')).toContainText(
    'device refclock offset',
  );
  await expectStability(section);

  // Aggregated range: min–max band and minimum-delay line, labelled as spread.
  await section.getByRole('button', { name: '7d' }).click();
  await expect(section.getByRole('button', { name: '7d' })).toHaveAttribute('aria-pressed', 'true');
  await expect(offset.getByTestId('chart-caption')).toContainText('min–max per 1 min');
  await expect(offset.getByTestId('chart-caption')).toContainText('not uncertainty');
  await expect(offset.getByTestId('chart-caption')).toContainText('minimum-delay');
  await expect(offset.getByTestId('chart')).not.toHaveAttribute('data-gaps', '0');
  await expect(delta.getByTestId('chart-caption')).toContainText('min–max per 1 min');

  await section.getByRole('button', { name: '1y' }).click();
  await expect(offset.getByTestId('chart-caption')).toContainText('min–max per 1 h');
  await expect(section.getByTestId('chart-reqrate').getByTestId('chart-caption')).toContainText('last 7 days only');
  void page;
}

test('dashboard graph section defaults to the first non-reference server', async ({ page }) => {
  await page.goto('/');
  const section = page.getByTestId('graph-section');
  await expect(section).toBeVisible();
  for (const r of ['1h', '24h', '7d', '30d', '1y']) {
    await expect(section.getByRole('button', { name: r, exact: true })).toBeVisible();
  }
  await expect(section.getByRole('button', { name: '1h' })).toHaveAttribute('aria-pressed', 'true');
  await expect(section.getByLabel('Server', { exact: true })).toHaveValue('1');
  await graphChecks(page, section);
});

test('dashboard graph section switches server; the reference has no Δ and no device charts', async ({ page }) => {
  await page.goto('/');
  const section = page.getByTestId('graph-section');
  await section.getByLabel('Server', { exact: true }).selectOption('2');
  await expectChart(section.getByTestId('chart-offset'));
  await expect(section.getByTestId('chart-delta')).toContainText('this is the reference server');
  await expect(section.getByTestId('chart-reqrate')).toHaveCount(0);
  await expect(section.getByTestId('chart-refclock')).toHaveCount(0);
});

test('server page shows the same charts for its server', async ({ page }) => {
  await page.goto('/server/1');
  const section = page.getByTestId('graph-section');
  await expect(section).toBeVisible();
  await expect(section.getByLabel('Server', { exact: true })).toHaveCount(0);
  await graphChecks(page, section);
});

test('compare page: Δ overlay of all public servers and the correlation matrix', async ({ page }) => {
  await page.goto('/compare');
  const overlay = page.getByTestId('chart-overlay');
  await expectChart(overlay);
  await expect(overlay.getByTestId('chart-caption')).toContainText('reference server');
  await expect(overlay.getByTestId('chart-caption')).toContainText('Common-view cancellation');
  await expect(overlay).toContainText('Meinberg LANTIME');

  // Two interleaved series (servers 1 and 3), each with its own outage.
  await expect(overlay).toContainText('Second');
  await expect(overlay.getByTestId('chart')).toHaveAttribute('data-gaps', '2');

  const m = page.getByTestId('matrix');
  await expect(m).toBeVisible();
  // Server 1 with itself: all 43 Δ, r = 1.
  await expect(m.getByTestId('cell-1-1')).toContainText('1.00');
  await expect(m.getByTestId('cell-1-1')).toContainText('N = 43');
  // Servers 1 and 3: epochs where both have a Δ (53 − 10 − 10).
  await expect(m.getByTestId('cell-1-3')).toContainText('N = 33');
  await expect(m.getByTestId('cell-1-3').locator('.r')).toHaveText(/^−?\d\.\d\d$/);
  // Reference mode: the reference has no Δ of its own and is left out, as in the overlay.
  await expect(m.getByTestId('cell-1-2')).toHaveCount(0);
  await expect(m).not.toContainText('Reference');
  await expect(page.getByTestId('matrix-note')).toContainText('left out');

  // The ± u bands are off by default (the scale fits the Δ lines) and can be shown.
  const bands = overlay.getByTestId('bands-toggle');
  await expect(bands).not.toBeChecked();
  await expect(overlay.getByTestId('chart-caption')).toContainText('bands are hidden');
  await bands.check();
  await expect(overlay.getByTestId('chart-caption')).toContainText('shaded: Δ ± u');

  await page.getByRole('button', { name: '30d' }).click();
  await expect(overlay.getByTestId('chart-caption')).toContainText('min–max per 1 min');
  await expect(page.getByTestId('matrix-note')).toContainText('last 7 days');
});

test('compare page: the cursor tooltip lists every server; a legend entry hides and shows its series', async ({ page }) => {
  await page.goto('/compare');
  const overlay = page.getByTestId('chart-overlay');
  await expectChart(overlay);
  const tip = overlay.getByTestId('chart-tooltip');
  await expect(tip).toBeHidden();
  const plot = (await overlay.locator('.u-over').boundingBox())!;
  await page.mouse.move(plot.x + plot.width * 0.7, plot.y + plot.height / 2);
  await expect(tip).toBeVisible();
  await expect(tip.locator('.tt-time')).toHaveText(/^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC$/);
  // One row per server, in legend order, each with Δ ± u (or — where it has none).
  const rows = tip.locator('.tt-row');
  await expect(rows).toHaveCount(2);
  await expect(rows.nth(0).locator('.tt-name')).toContainText('Meinberg LANTIME');
  await expect(rows.nth(1).locator('.tt-name')).toContainText('Second');
  for (const v of await tip.locator('.tt-value').allInnerTexts()) expect(v).toMatch(/^(?:[+−]?\d+(?:\.\d+)? ± \d+(?:\.\d+)? [nµm]?s|—)$/);
  await expect(tip.locator('.tt-value').filter({ hasText: '±' }).first()).toBeVisible();
  // The box stays inside the plot area.
  const b = (await tip.boundingBox())!;
  expect(b.x).toBeGreaterThanOrEqual(plot.x - 1);
  expect(b.x + b.width).toBeLessThanOrEqual(plot.x + plot.width + 1);
  // Leaving the plot hides it.
  await page.mouse.move(plot.x + plot.width / 2, plot.y - 40);
  await expect(tip).toBeHidden();

  // A legend entry is a toggle button with a filled swatch; a click hides the series.
  const second = overlay.getByRole('button', { name: /^Second/ });
  await expect(second).toHaveAttribute('aria-pressed', 'true');
  const marker = second.locator('.u-marker');
  const bg = await marker.evaluate((e) => getComputedStyle(e).backgroundColor);
  expect(bg).not.toBe('rgba(0, 0, 0, 0)');
  await second.click();
  await expect(second).toHaveAttribute('aria-pressed', 'false');
  await page.mouse.move(plot.x + plot.width * 0.7, plot.y + plot.height / 2);
  await expect(rows).toHaveCount(1);
  await expect(rows.nth(0).locator('.tt-name')).toContainText('Meinberg LANTIME');
  // Keyboard: Enter on the focused entry shows it again.
  await second.focus();
  await page.keyboard.press('Enter');
  await expect(second).toHaveAttribute('aria-pressed', 'true');
  await page.mouse.move(plot.x + plot.width * 0.7 + 3, plot.y + plot.height / 2);
  await expect(rows).toHaveCount(2);
  // Neither the legend click nor the key enlarged the chart.
  await expect(overlay.getByTestId('chart')).toHaveAttribute('aria-expanded', 'false');
});

for (const width of [1440, 400]) {
  test(`compare page at ${width} px: the legend names the servers and stays clear of the chart notes`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.goto('/compare');
    const overlay = page.getByTestId('chart-overlay');
    await expectChart(overlay);
    const legend = overlay.locator('.u-legend');
    // Legend rows are the server names; without the cursor they carry no value.
    await expect(legend).toContainText('Meinberg LANTIME');
    await expect(legend).toContainText('Second');
    const shown = await legend.innerText();
    expect(shown).not.toContain('Δ');
    expect(shown.replace(/^time.*$/m, '')).not.toContain('—');

    const noOverlap = async () => {
      const l = (await legend.boundingBox())!;
      // The caption is in the closed "About this chart" disclosure below the legend.
      const c = (await overlay.locator('details.disclose').boundingBox())!;
      const plot = (await overlay.locator('.u-over').boundingBox())!;
      expect(l.y).toBeGreaterThanOrEqual(plot.y + plot.height - 1);
      expect(c.y).toBeGreaterThanOrEqual(l.y + l.height - 1);
      expect(l.x + l.width).toBeLessThanOrEqual(width);
    };
    await noOverlap();
    // With the cursor on the plot the rows carry Δ ± u, which may wrap the legend.
    const plot = (await overlay.locator('.u-over').boundingBox())!;
    await page.mouse.move(plot.x + plot.width * 0.6, plot.y + plot.height / 2);
    await expect(legend).toContainText(/±/);
    await noOverlap();
  });
}

test('stability: while a new selection loads, the old data is marked and labelled by what it is', async ({ page }) => {
  let release!: () => void;
  const gate = new Promise<void>((r) => (release = r));
  await page.route((u) => u.pathname === '/api/v1/servers/1/stats', async (route) => {
    if (route.request().url().includes('series=delta_reference')) await gate;
    await route.continue();
  });
  await page.goto('/server/1');
  const st = page.getByTestId('chart-stability');
  await expect(st.getByTestId('chart-caption')).toContainText('of θ (offset)');
  await st.getByLabel('Series').selectOption('delta_reference');
  const note = st.getByTestId('stability-stale');
  await expect(note).toContainText('loading');
  await expect(note).toContainText('θ (offset)');
  // The caption keeps naming what is shown, not the new selection.
  await expect(st.getByTestId('chart-caption')).toContainText('of θ (offset)');
  release();
  await expect(note).toHaveCount(0);
  await expect(st.getByTestId('chart-caption')).toContainText('of Δ vs reference');
});

test('a click enlarges a card chart; a second click, the backdrop and Escape return it', async ({ page, context }) => {
  const violations = await watchCSP(context);
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  const chart = page.getByTestId('card-1').getByTestId('spark-theta').getByTestId('chart').first();
  await expect(chart.locator('canvas')).toBeVisible();
  const small = (await chart.boundingBox())!.width;
  await expect(chart).toHaveAttribute('aria-expanded', 'false');
  await chart.locator('canvas').click({ position: { x: 20, y: 20 } });
  await expect(chart).toHaveAttribute('aria-expanded', 'true');
  await expect.poll(async () => (await chart.boundingBox())!.width).toBeGreaterThan(1000);
  await expect(chart.locator('canvas').first()).toBeVisible();
  await chart.locator('canvas').click({ position: { x: 20, y: 20 } });
  await expect(chart).toHaveAttribute('aria-expanded', 'false');
  await expect.poll(async () => (await chart.boundingBox())!.width).toBeLessThanOrEqual(small + 1);
  await chart.focus();
  await page.keyboard.press('Enter');
  await expect(chart).toHaveAttribute('aria-expanded', 'true');
  await page.keyboard.press('Escape');
  await expect(chart).toHaveAttribute('aria-expanded', 'false');
  await chart.click();
  await page.getByTestId('chart-backdrop').click({ position: { x: 3, y: 3 } });
  await expect(chart).toHaveAttribute('aria-expanded', 'false');
  expect(violations).toEqual([]);
});
