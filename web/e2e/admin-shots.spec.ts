import { expect, test, type Page } from '@playwright/test';
import { summariseCSP, watchCSP } from './helpers';
import { base32Encode } from './totp';

// Screenshots of the sign-in views in both themes at phone and desktop
// width (SHOT_DIR, git-ignored). The admin API is mocked here, so the
// pictures show FAKE data only: the key below is the text "test-only-fake-
// seed!" and belongs to no account, and the recovery codes are made up.
const SHOT_DIR = process.env.SHOT_DIR ?? 'screenshots';
const FAKE_SECRET = base32Encode(Buffer.from('test-only-fake-seed!', 'ascii'));
const FAKE_URI = `otpauth://totp/TickTrace:e2e-admin?secret=${FAKE_SECRET}&issuer=TickTrace&algorithm=SHA1&digits=6&period=30`;
const FAKE_CODES = Array.from({ length: 10 }, (_, i) => `FAKE-TEST-ONLY-${String(i).padStart(4, '0')}-AAAA-BBBB`);

interface Mock {
  stage: 'anonymous' | 'totp' | 'full';
  mustChange?: boolean;
  totp?: boolean;
}

async function mockAdmin(page: Page, m: Mock) {
  await page.route('**/api/admin/**', (route) => {
    const path = new URL(route.request().url()).pathname.replace('/api/admin/', '');
    const method = route.request().method();
    const json = (body: unknown, status = 200) => route.fulfill({ status, json: body });
    if (path === 'csrf') return json({ csrf: 'mock-token', stage: m.stage });
    if (path === 'me' && m.stage === 'full') {
      return json({
        username: 'e2e-admin',
        must_change_password: m.mustChange ?? false,
        totp_enabled: m.totp ?? false,
        ...(m.totp ? { recovery_codes_left: 10 } : {}),
      });
    }
    // The overview's panels: a signed-in session gets empty data, not a 401
    // (a 401 ends the session and shows the login view).
    if (m.stage === 'full' && method === 'GET') {
      if (path === 'servers') return json({ servers: [] });
      if (path === 'audit') return json({ entries: [] });
      if (path === 'health') {
        return json({
          host_clock: { available: false, at: '', synced: false, status: 0, maxerror_us: 0, esterror_us: 0, offset_ns: 0, freq_ppb: 0, tai: 0 },
          timestamping: { tx: 'user', rx: 'user' },
          network_mode: 'isolated',
          interface: 'eth0',
          hardware_timestamping: { interface: 'eth0', status: 'unavailable', detail: '', note: '' },
          snmp_errors: null,
          kod_events: null,
          backed_off: null,
        });
      }
    }
    if (method === 'POST' && path === 'totp/enrol/start') return json({ secret: FAKE_SECRET, otpauth_uri: FAKE_URI });
    if (method === 'POST' && path === 'change-password') return json({ csrf: 'mock-token-3' });
    if (method === 'POST' && path === 'totp/enrol/confirm') return json({ csrf: 'mock-token-2', recovery_codes: FAKE_CODES });
    return json({ error: 'unauthorized' }, 401);
  });
}

const VIEWS: { name: string; mock: Mock; open: (page: Page) => Promise<void> }[] = [
  {
    name: 'login',
    mock: { stage: 'anonymous' },
    open: async (page) => {
      await page.goto('/admin');
      await expect(page.getByTestId('admin-login')).toHaveAttribute('data-step', 'password');
    },
  },
  {
    name: 'login-code',
    mock: { stage: 'totp' },
    open: async (page) => {
      await page.goto('/admin');
      await expect(page.getByTestId('admin-login')).toHaveAttribute('data-step', 'code');
    },
  },
  {
    name: 'forced-change',
    mock: { stage: 'full', mustChange: true },
    open: async (page) => {
      await page.goto('/admin');
      await expect(page.getByTestId('admin-forced-change')).toBeVisible();
      await page.getByLabel('New password', { exact: true }).fill('short-pass');
    },
  },
  {
    name: 'account',
    mock: { stage: 'full', totp: true },
    open: async (page) => {
      await page.goto('/admin/account');
      await expect(page.getByTestId('totp-status')).toHaveText('On');
    },
  },
  {
    name: 'totp-enrol',
    mock: { stage: 'full' },
    open: async (page) => {
      await page.goto('/admin/account');
      await page.getByRole('button', { name: 'Set up' }).click();
      await page.locator('#adm-enrol-password').fill('mock-password');
      await page.getByRole('button', { name: 'Continue' }).click();
      await expect(page.getByTestId('totp-qr')).toBeVisible();
      await expect(page.getByTestId('totp-secret')).toHaveText(FAKE_SECRET.replace(/(.{4})(?=.)/g, '$1 '));
    },
  },
  {
    name: 'recovery-codes',
    mock: { stage: 'full' },
    open: async (page) => {
      await page.goto('/admin/account');
      await page.getByRole('button', { name: 'Set up' }).click();
      await page.locator('#adm-enrol-password').fill('mock-password');
      await page.getByRole('button', { name: 'Continue' }).click();
      await page.locator('#adm-enrol-code').fill('000000');
      await page.getByRole('button', { name: 'Turn on' }).click();
      await expect(page.getByTestId('recovery-codes').locator('li')).toHaveCount(10);
    },
  },
];

// Behaviour that needs no real account, checked against the mocked API.

test('a refused start and an unreachable server read differently', async ({ page }) => {
  await page.route('**/api/admin/csrf', (r) => r.fulfill({ status: 403, json: { error: 'forbidden' } }));
  await page.goto('/admin');
  await expect(page.getByTestId('admin-failed')).toContainText('refused to start a sign-in session');
  await page.unroute('**/api/admin/csrf');
  await page.route('**/api/admin/csrf', (r) => r.abort('connectionrefused'));
  await page.getByRole('button', { name: 'Try again' }).click();
  await expect(page.getByTestId('admin-failed')).toContainText('could not be reached');
});

test('a password change during the two-factor set-up starts the set-up again', async ({ page }) => {
  await mockAdmin(page, { stage: 'full' });
  await page.goto('/admin/account');
  await page.getByRole('button', { name: 'Set up' }).click();
  await page.locator('#adm-enrol-password').fill('mock-password');
  await page.getByRole('button', { name: 'Continue' }).click();
  await expect(page.getByTestId('totp-enrol')).toHaveAttribute('data-step', 'scan');

  await page.locator('#acc-pw-current').fill('mock-password');
  await page.locator('#acc-pw-new').fill('mock-new-password-long-enough');
  await page.locator('#acc-pw-repeat').fill('mock-new-password-long-enough');
  await page.getByRole('button', { name: 'Change password' }).click();

  await expect(page.getByTestId('totp-enrol')).toHaveAttribute('data-step', 'password');
  await expect(page.getByTestId('totp-restarted')).toBeVisible();
  await expect(page.getByTestId('totp-secret')).toHaveCount(0);
  for (const id of ['#acc-pw-current', '#acc-pw-new', '#acc-pw-repeat']) await expect(page.locator(id)).toHaveValue('');
});

test('leaving the recovery codes asks first; the codes are gone after leaving', async ({ page }) => {
  await mockAdmin(page, { stage: 'full' });
  await page.goto('/admin/account');
  await page.getByRole('button', { name: 'Set up' }).click();
  await page.locator('#adm-enrol-password').fill('mock-password');
  await page.getByRole('button', { name: 'Continue' }).click();
  await page.locator('#adm-enrol-code').fill('000000');
  await page.getByRole('button', { name: 'Turn on' }).click();
  await expect(page.getByTestId('recovery-codes').locator('li')).toHaveCount(10);

  // The browser asks on reload (beforeunload); staying keeps the codes.
  let asked = 0;
  page.on('dialog', (d) => {
    asked++;
    expect(d.type()).toBe('beforeunload');
    void d.dismiss();
  });
  await page.getByTestId('recovery-saved').focus(); // a user gesture, which beforeunload needs
  await page.keyboard.press('Tab');
  await page.evaluate(() => location.reload());
  await expect.poll(() => asked).toBe(1);
  await expect(page.getByTestId('recovery-codes').locator('li')).toHaveCount(10);

  await page.getByRole('link', { name: 'Overview', exact: true }).click();
  await expect(page.getByTestId('recovery-leave')).toBeVisible();
  await expect(page.getByRole('button', { name: 'Stay' })).toBeFocused();
  await page.getByRole('button', { name: 'Leave without the codes' }).click();
  await expect(page).toHaveURL(/\/admin$/);
  // The overview has loaded its panels and the session is still on.
  await expect(page.getByTestId('admin-overview')).toBeVisible();
  await expect(page.locator('section[aria-labelledby="ov-health"]')).toContainText('not readable');
  await expect(page.getByTestId('admin-login')).toHaveCount(0);
  expect(await page.content()).not.toContain('FAKE-TEST-ONLY');
  // No question any more once the codes are gone.
  await page.reload();
  expect(asked).toBe(1);
});

for (const theme of ['dark', 'light'] as const) {
  for (const width of [390, 1440]) {
    test(`admin views, ${theme}, ${width} px`, async ({ browser }) => {
      const context = await browser.newContext({ viewport: { width, height: width === 390 ? 844 : 900 } });
      const violations = await watchCSP(context);
      await context.addInitScript((t) => localStorage.setItem('ticktrace.theme', t), theme);
      for (const view of VIEWS) {
        const page = await context.newPage();
        await mockAdmin(page, view.mock);
        await view.open(page);
        expect(await page.evaluate(() => document.documentElement.getAttribute('data-theme'))).toBe(theme);
        // Nothing is wider than the screen.
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
        expect(overflow, `${view.name} overflows by ${overflow}px`).toBeLessThanOrEqual(0);
        await page.screenshot({ path: `${SHOT_DIR}/admin-${view.name}-${theme}-${width}.png`, fullPage: true });
        await page.close();
      }
      for (const line of summariseCSP(violations)) console.log(`  ${line}`);
      expect(violations).toEqual([]);
      await context.close();
    });
  }
}
