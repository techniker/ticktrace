import { expect, test, type Page } from '@playwright/test';

// Theme toggle (system / dark / light), persisted per browser; a kiosk
// ?theme wins over the stored choice; storage that throws does not break it.

const themeAttr = (page: Page) => page.evaluate(() => document.documentElement.getAttribute('data-theme'));

test('the header toggle switches the theme and the choice survives a reload', async ({ page }) => {
  await page.goto('/');
  const group = page.getByRole('radiogroup', { name: 'Theme' });
  await expect(group).toBeVisible();
  await expect(group.getByRole('radio', { name: 'System' })).toBeChecked();
  expect(await themeAttr(page)).toBeNull();

  await group.getByRole('radio', { name: 'Light' }).check();
  expect(await themeAttr(page)).toBe('light');
  await page.reload();
  await expect(page.getByRole('radio', { name: 'Light' })).toBeChecked();
  expect(await themeAttr(page)).toBe('light');

  await page.getByRole('radio', { name: 'Dark' }).check();
  expect(await themeAttr(page)).toBe('dark');
  await page.getByRole('radio', { name: 'System' }).check();
  expect(await themeAttr(page)).toBeNull();
  await page.reload();
  expect(await themeAttr(page)).toBeNull();
});

test('kiosk ?theme wins over the stored choice; without it the stored choice applies', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('radio', { name: 'Light' }).check();
  await page.goto('/clock/digital?theme=dark');
  await expect(page.getByTestId('kiosk')).toBeVisible();
  expect(await themeAttr(page)).toBe('dark');
  await page.goto('/clock/digital');
  await expect(page.getByTestId('kiosk')).toBeVisible();
  expect(await themeAttr(page)).toBe('light');
});

test('the toggle works when localStorage throws', async ({ page }) => {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(e.message));
  await page.addInitScript(() => {
    const deny = () => {
      throw new DOMException('denied', 'SecurityError');
    };
    Object.defineProperty(window, 'localStorage', { get: deny, configurable: true });
  });
  await page.goto('/');
  await page.getByRole('radio', { name: 'Light' }).check();
  expect(await themeAttr(page)).toBe('light');
  await expect(page.getByTestId('card-1')).toBeVisible();
  expect(errors).toEqual([]);
});

test('analog face: solid dark hands on the light dial, white on the dark dial', async ({ page }) => {
  const handFill = () =>
    page.getByTestId('analog').locator('.hand').first().evaluate((el) => getComputedStyle(el).fill);
  await page.goto('/clock/analog?theme=light');
  await expect(page.getByTestId('analog')).toBeVisible();
  expect(await handFill()).toBe('rgb(21, 24, 31)');
  await page.goto('/clock/analog?theme=dark');
  await expect(page.getByTestId('analog')).toBeVisible();
  expect(await handFill()).toBe('rgb(255, 255, 255)');
});

test('status swatches differ in shape as well as colour', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByTestId('card-1').getByTestId('status')).toBeVisible();
  const shapes = await page
    .getByTestId('status')
    .evaluateAll((els) =>
      els.map((el) => el.querySelector('.swatch')?.getAttribute('data-shape') ?? ''),
    );
  expect(shapes.length).toBeGreaterThan(0);
  for (const s of shapes) expect(['circle', 'triangle', 'diamond', 'square']).toContain(s);
});

test('the theme is set before any app script runs (no flash)', async ({ page }) => {
  await page.goto('/');
  await page.getByRole('radio', { name: 'Light' }).check();
  // Without the app bundle only the inline script in index.html can set it.
  await page.route('**/assets/*.js', (r) => r.abort());
  await page.goto('/');
  expect(await themeAttr(page)).toBe('light');
  await page.goto('/clock/digital?theme=dark');
  expect(await themeAttr(page)).toBe('dark');
  await page.goto('/compare?theme=dark');
  expect(await themeAttr(page)).toBe('light');
});
