import { expect, test, type Page } from '@playwright/test';
import { config, mockSync } from './helpers';

// Wake and discontinuity handling: after the page becomes visible again, or
// when Date.now() jumps against performance.now(), the old mapping is not
// trusted. The clock then shows dimmed device time ("re-synchronising…")
// until a fresh burst has completed.

/** Replaces document.visibilityState/hidden and fires visibilitychange. */
async function setVisibility(page: Page, state: 'hidden' | 'visible') {
  await page.evaluate((s) => {
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => s });
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => s === 'hidden' });
    document.dispatchEvent(new Event('visibilitychange'));
  }, state);
}

async function expectSynced(page: Page) {
  await expect(page.getByTestId('clock')).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
  await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d\.\d{3}$/);
  await expect(page.getByTestId('bound')).toBeVisible();
  await expect(page.getByTestId('sync-status')).toHaveText('');
}

async function expectResync(page: Page) {
  await expect(page.getByTestId('clock')).toHaveAttribute('data-state', 'resync');
  await expect(page.getByTestId('sync-status')).toHaveText('re-synchronising… · device time, not yet corrected');
  await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d$/);
  await expect(page.getByTestId('bound')).toHaveCount(0);
  await expect(page.getByTestId('device-line')).toHaveText('Your device: offset —');
}

test('hidden then visible re-synchronises, then shows the corrected time again', async ({ page }) => {
  await config(page);
  const ws = await mockSync(page, 0);
  await page.goto('/');
  await expectSynced(page);

  // Hold the replies of the next burst for 1.5 s, so the resync is observable.
  ws.delayMs = 1_500;
  await setVisibility(page, 'hidden');
  // Hiding alone does not distrust the mapping: the event is handled
  // synchronously during dispatch, and two rendered frames later the clock is
  // still synced.
  await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r))));
  await expect(page.getByTestId('clock')).toHaveAttribute('data-state', 'synced');

  await setVisibility(page, 'visible');
  await expectResync(page);
  ws.delayMs = 0;
  await expectSynced(page);
});

test('a Date.now() jump re-synchronises and the shown time ignores the jump', async ({ page }) => {
  // Date.now() gets a test-controlled shift; performance.now() is untouched.
  await page.addInitScript(() => {
    const orig = Date.now.bind(Date);
    (window as unknown as { __shift: number }).__shift = 0;
    Date.now = () => orig() + (window as unknown as { __shift: number }).__shift;
  });
  await config(page);
  const ws = await mockSync(page, 0);
  await page.goto('/');
  await expectSynced(page);
  await expect(page.getByTestId('device-line')).toHaveText(/^Your device: offset [+−]\d+\.\d ms /);

  ws.delayMs = 1_500;
  // The device clock is set one hour ahead.
  await page.evaluate(() => ((window as unknown as { __shift: number }).__shift = 3_600_000));
  await expectResync(page);
  ws.delayMs = 0;
  await expectSynced(page);

  // The readout is still the server's time (the runner's clock here), and the
  // device line now reports the device about one hour ahead.
  const utc = new Intl.DateTimeFormat('en-GB', {
    timeZone: 'UTC',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23',
  });
  const shown = (await page.getByTestId('readout').textContent())!.slice(0, 8);
  const now = Date.now();
  expect([utc.format(now - 1000), utc.format(now), utc.format(now + 1000)]).toContain(shown);
  await expect(page.getByTestId('device-line')).toHaveText(/^Your device: offset \+(3599|3600)\d{3}\.\d ms ± .*$/);
});
