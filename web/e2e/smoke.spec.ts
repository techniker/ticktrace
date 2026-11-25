import { expect, test } from '@playwright/test';

test('dashboard shell renders a clock', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByTestId('clock')).toBeVisible();
});

test('deep links serve the app shell', async ({ page }) => {
  for (const path of ['/compare', '/server/1', '/clock/digital']) {
    await page.goto(path);
    await expect(page.locator('#app')).not.toBeEmpty();
  }
});

test('page makes no external requests', async ({ page, baseURL }) => {
  const origin = new URL(baseURL!).origin;
  const foreign: string[] = [];
  page.on('request', (r) => {
    const u = r.url();
    if (!u.startsWith(origin) && !u.startsWith('data:') && !u.startsWith('blob:')) foreign.push(u);
  });
  await page.goto('/');
  await expect(page.getByTestId('clock')).toBeVisible();
  await page.waitForLoadState('networkidle');
  expect(foreign).toEqual([]);
});

test('the site title setting names the header brand and the document, the kiosk included', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByTestId('brand')).toHaveText('E2E Time Lab');
  await expect(page).toHaveTitle('E2E Time Lab');
  await page.goto('/clock/digital');
  await expect(page.getByTestId('kiosk')).toBeVisible();
  await expect(page).toHaveTitle('E2E Time Lab');
});

test('the brand reads TickTrace when the dashboard config cannot be loaded', async ({ page }) => {
  await page.route('**/api/v1/dashboard', (r) => r.fulfill({ status: 503, json: { error: 'x' } }));
  await page.goto('/');
  await expect(page.getByTestId('clock')).toBeVisible();
  await expect(page.getByTestId('brand')).toHaveText('TickTrace');
  await expect(page).toHaveTitle('TickTrace');
});

test('the licence texts of the bundled packages are served', async ({ request }) => {
  for (const name of ['svelte', 'uplot']) {
    const res = await request.get(`/assets/licences/${name}-LICENSE.txt`);
    expect(res.status()).toBe(200);
    expect(await res.text()).toContain('Permission is hereby granted, free of charge');
  }
  const index = await (await request.get('/assets/licences/index.txt')).text();
  expect(index).toMatch(/^svelte \d+\.\d+\.\d+ \(MIT\)/m);
  expect(index).toMatch(/^uplot \d+\.\d+\.\d+ \(MIT\)/m);
  expect((await request.get('/assets/OFL-JetBrainsMono.txt')).status()).toBe(200);
});
