import { expect, test } from '@playwright/test';
import { config, mockSync } from './helpers';

// Kiosk options beyond clock.spec.ts: the accepted spellings of the flags,
// ?theme on every face, ?tz on the analog and LED faces, and ?theme beating
// the visitor's stored choice.

for (const [q, seconds, beep] of [
  ['seconds=no&beep=yes', 'false', 'true'],
  ['seconds=0&beep=on', 'false', 'true'],
  ['seconds=FALSE&beep=TRUE', 'false', 'true'],
  ['seconds=maybe&beep=maybe', 'true', 'false'],
  ['seconds=1&beep=0', 'true', 'false'],
] as const) {
  test(`flags: ?${q}`, async ({ page }) => {
    await config(page);
    await page.goto(`/clock/digital?${q}`);
    const k = page.getByTestId('kiosk');
    await expect(k).toHaveAttribute('data-seconds', seconds);
    await expect(k).toHaveAttribute('data-beep', beep);
    await expect(page.getByTestId('beep-toggle')).toHaveCount(beep === 'true' ? 1 : 0);
  });
}

for (const face of ['digital', 'analog', 'led']) {
  test(`?theme=dark and ?theme=light apply on the ${face} face; other values follow the page default`, async ({ page }) => {
    await config(page);
    await page.goto(`/clock/${face}?theme=dark`);
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-face', face);
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
    await page.goto(`/clock/${face}?theme=light`);
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
    await page.goto(`/clock/${face}?theme=sepia`);
    await expect(page.getByTestId('kiosk')).toBeVisible();
    await expect(page.locator('html')).not.toHaveAttribute('data-theme', /.+/);
  });
}

test('?theme wins over the stored theme choice, which applies again on the dashboard', async ({ page }) => {
  await config(page);
  await page.goto('/');
  await page.evaluate(() => localStorage.setItem('ticktrace.theme', 'light'));
  await page.goto('/clock/digital?theme=dark');
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'dark');
  await page.goto('/');
  await expect(page.getByTestId('clock')).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
});

for (const face of ['analog', 'led'] as const) {
  test(`?tz applies on the ${face} face`, async ({ page }) => {
    await config(page, { display_tz: 'Europe/Berlin' });
    await mockSync(page, 0);
    await page.goto(`/clock/${face}?tz=America/New_York`);
    const k = page.getByTestId('kiosk');
    await expect(k).toHaveAttribute('data-tz', 'America/New_York');
    await expect(k).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });
    const ny = new Intl.DateTimeFormat('en-GB', { timeZone: 'America/New_York', hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
    const now = Date.now();
    const text =
      face === 'analog'
        ? await page.getByTestId('inner-readout').textContent()
        : await page.getByTestId('led').textContent();
    expect([ny.format(now - 1000), ny.format(now)]).toContain(text!.slice(0, 5));
  });
}
