import { expect, test, type Page } from '@playwright/test';

// Every public route loads directly (deep link), renders its own content and
// raises no page error; in-app navigation between them works without a reload.

function collectErrors(page: Page): string[] {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  return errors;
}

const ROUTES: { path: string; check: (p: Page) => Promise<void> }[] = [
  {
    path: '/',
    check: async (p) => {
      await expect(p.getByTestId('clock')).toBeVisible();
      await expect(p.getByTestId('cards')).toBeVisible();
      await expect(p.getByTestId('card-1')).toBeVisible();
    },
  },
  {
    path: '/compare',
    check: async (p) => {
      await expect(p.getByRole('heading', { level: 1, name: 'Compare' })).toBeVisible();
      await expect(p.getByTestId('matrix')).toBeVisible();
    },
  },
  {
    path: '/graphs',
    check: async (p) => {
      await expect(p.getByRole('heading', { level: 1, name: 'Graphs' })).toBeVisible();
      await expect(p.getByTestId('graph-lab-offset')).toBeVisible();
    },
  },
  {
    path: '/server/1',
    check: async (p) => {
      await expect(p.getByRole('heading', { level: 1, name: 'Meinberg LANTIME' })).toBeVisible();
      await expect(p.getByTestId('status-detail')).toBeVisible();
    },
  },
  {
    path: '/server/999',
    check: async (p) => {
      await expect(p.getByText('No public server with id 999.')).toBeVisible();
    },
  },
  ...['digital', 'analog', 'led'].map((face) => ({
    path: `/clock/${face}`,
    check: async (p: Page) => {
      await expect(p.getByTestId('kiosk')).toHaveAttribute('data-face', face);
      await expect(p.getByTestId('kiosk')).toHaveAttribute('data-state', 'synced', { timeout: 15_000 });
    },
  })),
];

for (const r of ROUTES) {
  test(`route ${r.path} renders without page errors`, async ({ page }) => {
    const errors = collectErrors(page);
    const res = await page.goto(r.path);
    expect(res?.status()).toBe(200);
    await r.check(page);
    expect(errors).toEqual([]);
  });
}

test('an unknown path is a plain 404 from the server, not the app shell', async ({ page }) => {
  const res = await page.goto('/no/such/page');
  expect(res?.status()).toBe(404);
  await expect(page.locator('#app')).toHaveCount(0);
});

test('history navigation to an unknown path shows the in-app Not found page', async ({ page }) => {
  const errors = collectErrors(page);
  await page.goto('/');
  await expect(page.getByTestId('clock')).toBeVisible();
  await page.evaluate(() => {
    history.pushState(null, '', '/no/such/page');
    dispatchEvent(new PopStateEvent('popstate'));
  });
  await expect(page.getByRole('heading', { level: 1, name: 'Not found' })).toBeVisible();
  await page.goBack();
  await expect(page.getByTestId('clock')).toBeVisible();
  expect(errors).toEqual([]);
});

test('the header links navigate in-app without a full reload', async ({ page }) => {
  const errors = collectErrors(page);
  await page.goto('/');
  await expect(page.getByTestId('cards')).toBeVisible();
  await page.evaluate(() => ((window as unknown as { __marker: number }).__marker = 1));
  const nav = page.getByRole('navigation', { name: 'Main' });
  await nav.getByRole('link', { name: 'Compare' }).click();
  await expect(page).toHaveURL(/\/compare$/);
  await expect(page.getByTestId('matrix')).toBeVisible();
  await nav.getByRole('link', { name: 'Dashboard' }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByTestId('cards')).toBeVisible();
  // Still the same document: the marker survived both navigations.
  expect(await page.evaluate(() => (window as unknown as { __marker?: number }).__marker)).toBe(1);
  expect(errors).toEqual([]);
});
