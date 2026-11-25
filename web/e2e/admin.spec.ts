import { expect, test, type Page } from '@playwright/test';
import { INITIAL_PASSWORD, PASSWORD, USER } from './account';
import { summariseCSP, watchCSP } from './helpers';
import { Authenticator, hotp } from './totp';

// The admin sign-in flows against the real app behind the TLS proxy of the
// compose stack (project "admin", see playwright.config.ts).
//
// The test-only account is described in account.ts. At the end of this file
// the account has PASSWORD and no two-factor authentication; manage.spec.ts
// continues from there.

const SESSION_COOKIE = '__Host-tt_session';

/**
 * The server lets one client check credentials 10 times at once, then once
 * every 6 s (internal/auth AuthRateLimit). Every request of this file that
 * checks a password or code takes a turn here first, so the run stays inside
 * that limit however fast the browser is.
 */
class Turns {
  private taken = 0;
  private readonly start = Date.now();
  async take(): Promise<void> {
    this.taken++;
    const earliest = this.start + Math.max(0, this.taken - 9) * 6500;
    const wait = earliest - Date.now();
    if (wait > 0) await new Promise((r) => setTimeout(r, wait));
  }
}

async function signIn(page: Page, turns: Turns, password: string) {
  await expect(page.getByTestId('admin-login')).toHaveAttribute('data-step', 'password');
  await page.getByLabel('Username').fill(USER);
  await page.getByLabel('Password', { exact: true }).fill(password);
  await turns.take();
  await page.getByRole('button', { name: 'Sign in' }).click();
}

async function signOut(page: Page) {
  await page.getByTestId('admin-logout').click();
  await expect(page.getByTestId('admin-login')).toBeVisible();
  await expect(page.getByTestId('admin-notice')).toHaveText('You are signed out.');
}

test('the test authenticator matches RFC 6238 appendix B (SHA-1)', () => {
  const key = Buffer.from('12345678901234567890', 'ascii');
  // T = 59 s, 1111111109 s, 2000000000 s: 94287082, 07081804, 69279037 (last six digits).
  expect(hotp(key, Math.floor(59 / 30))).toBe('287082');
  expect(hotp(key, Math.floor(1111111109 / 30))).toBe('081804');
  expect(hotp(key, Math.floor(2000000000 / 30))).toBe('279037');
});

test('the public page does not load the admin code; /admin does', async ({ page, request }) => {
  const urls: string[] = [];
  page.on('request', (r) => urls.push(new URL(r.url()).pathname));
  await page.goto('/');
  await expect(page.getByTestId('brand')).toBeVisible();
  await page.waitForLoadState('networkidle');
  const scripts = urls.filter((u) => u.endsWith('.js'));
  expect(scripts.length).toBeGreaterThan(0);
  expect(urls.filter((u) => /\/assets\/Admin-/.test(u))).toEqual([]);
  expect(urls.filter((u) => u.startsWith('/api/admin'))).toEqual([]);
  // The scripts the public page did load hold none of the admin code.
  for (const u of scripts) {
    const body = await (await request.get(u)).text();
    expect(body, u).not.toContain('totp/enrol');
    expect(body, u).not.toContain('X-CSRF-Token');
  }

  urls.length = 0;
  await page.goto('/admin');
  await expect(page.getByTestId('admin-login')).toBeVisible();
  expect(urls.some((u) => /^\/assets\/Admin-[\w-]+\.js$/.test(u))).toBe(true);
  expect(urls.some((u) => /^\/assets\/Admin-[\w-]+\.css$/.test(u))).toBe(true);
});

test('over plain HTTP on another host the login says that HTTPS is needed', async ({ browser }) => {
  test.skip(!process.env.BASE_URL?.startsWith('http://') || /\/\/(localhost|127\.0\.0\.1)[:/]/.test(process.env.BASE_URL), 'needs the plain-HTTP address of the stack');
  const context = await browser.newContext({ baseURL: process.env.BASE_URL });
  const page = await context.newPage();
  await page.goto('/admin');
  await expect(page.getByTestId('admin-login')).toBeVisible();
  await expect(page.getByTestId('admin-needs-https')).toContainText('The admin area needs HTTPS.');
  await context.close();
});

test('admin pages and API carry the admin headers', async ({ request }) => {
  // Without a session the API tells nothing but "unauthorized".
  expect((await request.get('/api/admin/me')).status()).toBe(401);
  for (const path of ['/admin', '/admin/login', '/admin/account', '/api/admin/csrf', '/api/admin/me']) {
    const h = (await request.get(path)).headers();
    expect(h['content-security-policy'], path).toContain("frame-ancestors 'none'");
    expect(h['content-security-policy'], path).toContain("default-src 'none'");
    expect(h['content-security-policy-report-only'], path).toBeUndefined();
    expect(h['x-frame-options'], path).toBe('DENY');
    expect(h['cache-control'], path).toBe('no-store');
    expect(h['cross-origin-opener-policy'], path).toBe('same-origin');
  }
  // The csrf request above started a login pre-session: that is not signed in either.
  const me = await request.get('/api/admin/me');
  expect(me.status()).toBe(403);
  expect(await me.json()).toMatchObject({ code: 'pre_auth', stage: 'anonymous' });
});

test('bootstrap login, forced change, two-factor enrolment, recovery codes, other sessions', async ({ browser }) => {
  test.setTimeout(240_000);
  const turns = new Turns();
  const context = await browser.newContext();
  const violations = await watchCSP(context);
  const page = await context.newPage();
  const cookie = async () => (await context.cookies()).find((c) => c.name === SESSION_COOKIE);

  await test.step('an admin address without a session leads to the login', async () => {
    await page.goto('/admin/account');
    await expect(page.getByTestId('admin-login')).toBeVisible();
    await expect(page).toHaveURL(/\/admin\/login$/);
    await expect(page.getByLabel('Username')).toBeFocused();
    await expect(page.getByLabel('Username')).toHaveAttribute('autocomplete', 'username');
    await expect(page.getByLabel('Password', { exact: true })).toHaveAttribute('autocomplete', 'current-password');
  });

  await test.step('a wrong password gets the generic answer', async () => {
    await signIn(page, turns, 'not-the-password-at-all');
    await expect(page.getByTestId('admin-error')).toHaveText('Invalid credentials.');
    const pw = page.getByLabel('Password', { exact: true });
    await expect(pw).toHaveValue('');
    // The error belongs to the field to retype, and the cursor is there.
    await expect(pw).toBeFocused();
    await expect(pw).toHaveAttribute('aria-invalid', 'true');
    await expect(pw).toHaveAttribute('aria-describedby', 'adm-login-error');
    await expect(page.locator('#adm-login-error')).toHaveText('Invalid credentials.');
    await expect(page.getByTestId('admin-needs-https')).toHaveCount(0);
    // The account is held back for 1 s after its first failure.
    await page.waitForTimeout(1500);
  });

  await test.step('the bootstrap account must change its password first', async () => {
    await signIn(page, turns, INITIAL_PASSWORD);
    await expect(page.getByTestId('admin-forced-change')).toBeVisible();
    await expect(page).toHaveURL(/\/admin\/password$/);
    const c = await cookie();
    expect(c).toMatchObject({ secure: true, httpOnly: true, sameSite: 'Strict', path: '/' });
    // Nothing else is reachable meanwhile, not even by address.
    await page.goto('/admin/account');
    await expect(page.getByTestId('admin-forced-change')).toBeVisible();
    await expect(page).toHaveURL(/\/admin\/password$/);
    await expect(page.getByLabel('Current password')).toHaveAttribute('autocomplete', 'current-password');
    await expect(page.getByLabel('New password', { exact: true })).toHaveAttribute('autocomplete', 'new-password');
  });

  await test.step("a weak new password is refused with the server's reason", async () => {
    await page.getByLabel('Current password').fill(INITIAL_PASSWORD);
    await page.getByLabel('New password', { exact: true }).fill('short-pass');
    await expect(page.getByTestId('adm-forced-hint')).toContainText('10 of at least 15 characters.');
    await page.getByLabel('New password again').fill('short-pass');
    await turns.take();
    await page.getByRole('button', { name: 'Set password and continue' }).click();
    await expect(page.getByTestId('adm-forced-error')).toHaveText('The password must be at least 15 characters long.');
    const nw = page.getByLabel('New password', { exact: true });
    await expect(nw).toBeFocused();
    await expect(nw).toHaveAttribute('aria-invalid', 'true');
    await expect(nw).toHaveAttribute('aria-describedby', 'adm-forced-hint adm-forced-error');
    await expect(page.getByTestId('admin-forced-change')).toBeVisible();
  });

  await test.step('a compliant one is accepted and opens the admin area', async () => {
    await page.getByLabel('Current password').fill(INITIAL_PASSWORD);
    await page.getByLabel('New password', { exact: true }).fill(PASSWORD);
    await page.getByLabel('New password again').fill(PASSWORD);
    await turns.take();
    await page.getByRole('button', { name: 'Set password and continue' }).click();
    await expect(page.getByTestId('admin-overview')).toBeVisible();
    await expect(page).toHaveURL(/\/admin$/);
    await expect(page.getByTestId('admin-user')).toHaveText(USER);
    await expect(page.getByTestId('admin-notice')).toContainText('Password changed.');
    await expect(page.getByTestId('overview-totp')).toHaveText('Off');
  });

  await test.step('sign out, sign in with the new password', async () => {
    await signOut(page);
    expect(await cookie()).toBeUndefined();
    await signIn(page, turns, PASSWORD);
    await expect(page.getByTestId('admin-overview')).toBeVisible();
  });

  let auth!: Authenticator;
  let secret = '';
  let codes: string[] = [];

  await test.step('enrol two-factor authentication: QR code, key, confirming code', async () => {
    await page.getByRole('link', { name: 'Account', exact: true }).click();
    await expect(page).toHaveURL(/\/admin\/account$/);
    await expect(page.getByTestId('totp-status')).toHaveText('Off');
    await page.getByRole('button', { name: 'Set up' }).click();
    await page.locator('#adm-enrol-password').fill(PASSWORD);
    await turns.take();
    await page.getByRole('button', { name: 'Continue' }).click();

    await expect(page.getByTestId('totp-enrol')).toHaveAttribute('data-step', 'scan');
    const qr = page.getByTestId('totp-qr');
    await expect(qr).toBeVisible();
    expect(Number(await qr.getAttribute('data-modules'))).toBeGreaterThanOrEqual(29);
    // Drawn as SVG elements: no image, no inline style anywhere on the page.
    expect(await qr.evaluate((el) => el.tagName.toLowerCase())).toBe('svg');
    expect(await page.locator('[data-testid="totp-enrol"] img').count()).toBe(0);
    expect(await page.locator('[style]').count()).toBe(0);

    secret = ((await page.getByTestId('totp-secret').textContent()) ?? '').replace(/\s/g, '');
    expect(secret).toMatch(/^[A-Z2-7]{32}$/);
    auth = new Authenticator(secret);
    await expect(page.locator('#adm-enrol-code')).toHaveAttribute('autocomplete', 'one-time-code');
    await page.locator('#adm-enrol-code').fill(await auth.next());
    await turns.take();
    await page.getByRole('button', { name: 'Turn on' }).click();
  });

  await test.step('the recovery codes are shown once', async () => {
    await expect(page.getByTestId('totp-enrol')).toHaveAttribute('data-step', 'codes');
    codes = await page.getByTestId('recovery-codes').locator('li').allTextContents();
    expect(codes).toHaveLength(10);
    expect(new Set(codes).size).toBe(10);
    // The key is gone from the page as soon as it is confirmed.
    await expect(page.getByTestId('totp-secret')).toHaveCount(0);
    expect(await page.content()).not.toContain(secret.slice(0, 16));

    // Leaving by a link is held back while the codes show.
    await page.getByRole('link', { name: 'Overview', exact: true }).click();
    await expect(page.getByTestId('recovery-leave')).toContainText('You will not see these codes again.');
    await expect(page).toHaveURL(/\/admin\/account$/);
    await page.getByRole('button', { name: 'Stay' }).click();
    await expect(page.getByTestId('recovery-leave')).toHaveCount(0);
    await expect(page.getByTestId('recovery-codes').locator('li')).toHaveCount(10);
    // So is signing out.
    await page.getByTestId('admin-logout').click();
    await expect(page.getByTestId('recovery-leave')).toBeVisible();
    await page.getByRole('button', { name: 'Stay' }).click();
    await expect(page.getByTestId('admin-user')).toHaveText(USER);

    await page.getByTestId('recovery-saved').click();
    await expect(page.getByTestId('totp-status')).toHaveText('On');
    await expect(page.getByTestId('recovery-left')).toHaveText('10');
    await expect(page.getByTestId('recovery-codes')).toHaveCount(0);
    expect(await page.content()).not.toContain(codes[0]);

    // Nothing of it was put into the browser's storage, and a reload does not bring it back.
    const stored = await page.evaluate(() => JSON.stringify([{ ...localStorage }, { ...sessionStorage }]));
    for (const s of [secret, codes[0], PASSWORD]) expect(stored).not.toContain(s);
    await page.reload();
    await expect(page.getByTestId('totp-status')).toHaveText('On');
    const html = await page.content();
    expect(html).not.toContain(codes[0]);
    expect(html).not.toContain(secret.slice(0, 16));
  });

  await test.step('signing in now needs a code', async () => {
    await signOut(page);
    await signIn(page, turns, PASSWORD);
    await expect(page.getByTestId('admin-login')).toHaveAttribute('data-step', 'code');
    const code = page.getByLabel('Code from your authenticator app');
    await expect(code).toBeFocused();
    await expect(code).toHaveAttribute('autocomplete', 'one-time-code');
    // Half-way is not signed in: a reload stays on the code step.
    await page.reload();
    await expect(page.getByTestId('admin-login')).toHaveAttribute('data-step', 'code');
    await page.getByLabel('Code from your authenticator app').fill(await auth.next());
    await turns.take();
    await page.getByRole('button', { name: 'Continue' }).click();
    await expect(page.getByTestId('admin-overview')).toBeVisible();
    await expect(page.getByTestId('overview-totp')).toHaveText('On');
  });

  await test.step('new recovery codes replace the old ones and are shown once', async () => {
    await page.getByRole('link', { name: 'Account', exact: true }).click();
    await expect(page.getByTestId('recovery-left')).toHaveText('10');
    await page.getByTestId('regen-open').click();
    await page.locator('#acc-regen-password').fill(PASSWORD);
    await page.locator('#acc-regen-code').fill(await auth.next());
    await turns.take();
    await page.getByRole('button', { name: 'Make new recovery codes' }).click();
    await expect(page.getByTestId('recovery-codes').locator('li')).toHaveCount(10);
    const fresh = await page.getByTestId('recovery-codes').locator('li').allTextContents();
    for (const c of fresh) expect(codes).not.toContain(c);
    // The same guard as at enrolment.
    await page.getByRole('link', { name: 'Overview', exact: true }).click();
    await expect(page.getByTestId('recovery-leave')).toBeVisible();
    await page.getByRole('button', { name: 'Stay' }).click();
    await page.getByTestId('recovery-saved').click();
    await expect(page.getByTestId('recovery-codes')).toHaveCount(0);
    await expect(page.getByTestId('recovery-left')).toHaveText('10');
    expect(await page.content()).not.toContain(fresh[0]);
    codes = fresh;
  });

  const other = await browser.newContext();
  const otherViolations = await watchCSP(other);
  const page2 = await other.newPage();

  await test.step('a second browser signs in with a recovery code', async () => {
    await page2.goto('/admin');
    await signIn(page2, turns, PASSWORD);
    await expect(page2.getByTestId('admin-login')).toHaveAttribute('data-step', 'code');
    await page2.getByTestId('admin-switch-factor').click();
    await expect(page2.getByTestId('admin-login')).toHaveAttribute('data-step', 'recovery');
    await page2.getByLabel('Recovery code').fill(codes[0]);
    await turns.take();
    await page2.getByRole('button', { name: 'Continue' }).click();
    await expect(page2.getByTestId('admin-overview')).toBeVisible();
    await expect(page2.getByTestId('admin-notice')).toContainText('Recovery code used. 9 left.');
  });

  await test.step('the first browser signs the other one out', async () => {
    await page.getByRole('link', { name: 'Account', exact: true }).click();
    await page.getByRole('button', { name: 'Sign out other sessions' }).click();
    await expect(page.getByTestId('sessions-note')).toHaveText('1 other session signed out.');
    // This session goes on.
    await page.reload();
    await expect(page.getByTestId('totp-status')).toHaveText('On');
    await expect(page.getByTestId('recovery-left')).toHaveText('9');
  });

  await test.step('the ended session is sent to the login on its next request', async () => {
    await page2.getByRole('link', { name: 'Account', exact: true }).click();
    await expect(page2.getByTestId('account-sessions')).toBeVisible();
    await page2.getByRole('button', { name: 'Sign out other sessions' }).click();
    await expect(page2.getByTestId('admin-login')).toBeVisible();
    await expect(page2).toHaveURL(/\/admin\/login$/);
    await expect(page2.getByTestId('admin-notice')).toHaveText('Your session has ended. Sign in again.');
    // And on a fresh load of an admin page as well.
    await page2.goto('/admin/account');
    await expect(page2.getByTestId('admin-login')).toBeVisible();
    await expect(page2).toHaveURL(/\/admin\/login$/);
  });

  await test.step('a session whose cookie is gone is sent to the login too', async () => {
    await context.clearCookies({ name: SESSION_COOKIE });
    await page.getByRole('button', { name: 'Sign out other sessions' }).click();
    await expect(page.getByTestId('admin-login')).toBeVisible();
    await expect(page.getByTestId('admin-notice')).toHaveText('Your session has ended. Sign in again.');
  });

  await test.step('sign in with another recovery code; a used one no longer works', async () => {
    await signIn(page, turns, PASSWORD);
    await page.getByTestId('admin-switch-factor').click();
    await page.getByLabel('Recovery code').fill(codes[1]);
    await turns.take();
    await page.getByRole('button', { name: 'Continue' }).click();
    // After signing in the page asked for first (the account page) opens.
    await expect(page.getByTestId('account-totp')).toBeVisible();
    await expect(page).toHaveURL(/\/admin\/account$/);
    await expect(page.getByTestId('admin-notice')).toContainText('Recovery code used. 8 left.');
    await expect(page.getByTestId('recovery-left')).toHaveText('8');
  });

  await test.step('turn two-factor authentication off with password and code', async () => {
    await page.getByRole('button', { name: 'Turn off' }).click();
    await page.locator('#acc-off-password').fill(PASSWORD);
    await page.locator('#acc-off-code').fill(await auth.next());
    await turns.take();
    await page.getByTestId('totp-disable-form').getByRole('button', { name: 'Turn off' }).click();
    await expect(page.getByTestId('totp-status')).toHaveText('Off');
    await expect(page.getByTestId('totp-note')).toContainText('Two-factor authentication is off.');
    await signOut(page);
    await signIn(page, turns, PASSWORD);
    await expect(page.getByTestId('admin-overview')).toBeVisible();
    await signOut(page);
  });

  const all = [...violations, ...otherViolations];
  console.log(`CSP violations on the admin pages: ${all.length === 0 ? 'none' : ''}`);
  for (const line of summariseCSP(all)) console.log(`  ${line}`);
  expect(all).toEqual([]);
  await other.close();
  await context.close();
});
