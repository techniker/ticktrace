import { expect, test, type BrowserContext, type Page } from '@playwright/test';
import { PASSWORD, USER } from './account';
import { summariseCSP, watchCSP, type Violation } from './helpers';

// The management pages against the real app behind the TLS proxy (project
// "manage": after the public tests and after admin.spec.ts, which leaves the
// test account with PASSWORD and without two-factor authentication).
//
// One sign-in for the whole file: the server limits credential checks per
// client address (10, then one every 6 s), and admin.spec.ts has used most of
// that. Every test below shares the one signed-in page.
//
// The stack runs without monitoring and its hosts end in .invalid, so "Test
// now" cannot succeed: the tests check that the failure is shown as one.

const SHOT_DIR = process.env.SHOT_DIR ?? 'screenshots';
// TEST ONLY: made-up SNMP credentials for a host that does not exist.
const FAKE_COMMUNITY = 'e2e-fake-community-7421';
const FAKE_AUTH_PASS = 'e2e-fake-auth-pass-5512';
const FAKE_PRIV_PASS = 'e2e-fake-priv-pass-9034';
const FAKE_API_PASS = 'e2e-fake-api-pass-3318';
const SECOND_USER = 'e2e-second';
const SECOND_PASSWORD = 'test-only-third-orchard-violin';

test.describe.configure({ mode: 'serial' });

let context: BrowserContext;
let page: Page;
let violations: Violation[];
let serverPath = '';

test.beforeAll(async ({ browser }) => {
  test.setTimeout(60_000);
  context = await browser.newContext();
  violations = await watchCSP(context);
  // Dark theme throughout, for the screenshots.
  await context.addInitScript(() => localStorage.setItem('ticktrace.theme', 'dark'));
  page = await context.newPage();
  // Let the credential rate limit of this address recover by one attempt.
  await page.waitForTimeout(6500);
  await page.goto('/admin/servers');
  await page.getByLabel('Username').fill(USER);
  await page.getByLabel('Password', { exact: true }).fill(PASSWORD);
  await page.getByRole('button', { name: 'Sign in' }).click();
  // The page asked for opens after signing in.
  await expect(page.getByTestId('servers-table')).toBeVisible();
  await expect(page).toHaveURL(/\/admin\/servers$/);
});

test.afterAll(async () => {
  await context?.close();
});

/**
 * Waits long enough for the server to allow this address one more
 * credential check (one every 6 s once the burst is used up). Creating a
 * user and setting a password each count as one.
 */
const pace = () => page.waitForTimeout(6500);

/**
 * None of the fake credentials is anywhere on the page: not in its markup
 * and not left in a form field (a field's typed value is not part of the
 * markup, so the fields are read as well).
 */
async function expectNoSecretsOnPage(p: Page) {
  const html = await p.content();
  const typed = await p.evaluate(() =>
    [...document.querySelectorAll('input, textarea')].map((el) => (el as HTMLInputElement | HTMLTextAreaElement).value).join('\n'),
  );
  for (const s of [FAKE_COMMUNITY, FAKE_AUTH_PASS, FAKE_PRIV_PASS, FAKE_API_PASS, SECOND_PASSWORD, PASSWORD]) {
    expect(html).not.toContain(s);
    expect(typed).not.toContain(s);
  }
}

test('servers: the list shows status, visibility, reference and SNMP', async () => {
  const row = page.getByTestId('server-row-2');
  await expect(row).toContainText('Reference');
  await expect(row).toContainText('ntp2.e2e.invalid:123');
  await expect(row.locator('td').nth(3)).toHaveText('yes'); // public
  await expect(row.locator('td').nth(4)).toHaveText('yes'); // reference
  await expect(page.getByTestId('server-row-3').locator('td').nth(5)).toHaveText('not set');
});

test('servers: add one; the server names what it does not accept', async () => {
  await page.getByTestId('server-add').click();
  await expect(page).toHaveURL(/\/admin\/servers\/new$/);
  // Every field the server refuses is marked, not only the first.
  await page.getByRole('button', { name: 'Add server' }).click();
  await expect(page.getByTestId('srv-host-error')).toBeVisible();
  await expect(page.getByTestId('srv-label-error')).toBeVisible();

  await page.locator('#srv-host').fill('http://not a host');
  await page.locator('#srv-label').fill('E2E added');
  await page.getByRole('button', { name: 'Add server' }).click();
  const host = page.locator('#srv-host');
  await expect(page.getByTestId('srv-label-error')).toHaveCount(0);
  await expect(page.getByTestId('srv-host-error')).toContainText('want an IP address or a DNS name');
  await expect(host).toHaveAttribute('aria-invalid', 'true');
  await expect(host).toHaveAttribute('aria-describedby', /srv-host-error/);

  // A limit that is not a whole number of nanoseconds is stopped at the field.
  await host.fill('added.e2e.invalid');
  await page.locator('#srv-offset').fill('0.5');
  await page.getByTestId('srv-offset-unit').selectOption('ns');
  await page.getByRole('button', { name: 'Add server' }).click();
  await expect(page.getByTestId('srv-offset-error')).toContainText('whole number of nanoseconds');

  await page.locator('#srv-offset').fill('1.5');
  await page.getByTestId('srv-offset-unit').selectOption('ms');
  await page.locator('#srv-temp').fill('60');
  await page.getByTestId('srv-public').check();
  await page.getByRole('button', { name: 'Add server' }).click();
  await expect(page.getByTestId('server-title')).toHaveText('E2E added');
  await expect(page.getByTestId('server-note')).toContainText('Server E2E added added.');
  await expect(page).toHaveURL(/\/admin\/servers\/\d+$/);
  serverPath = new URL(page.url()).pathname;

  // The limit was stored exactly: 1.5 ms is 1500000 ns.
  const id = serverPath.split('/').pop();
  const stored = await page.evaluate(async (n) => (await (await fetch(`/api/admin/servers/${n}`)).json()).limits, id);
  expect(stored).toEqual({ offset_ns: 1_500_000, root_dist_ns: null, delay_ns: null, temp_c: 60 });
  await page.reload();
  await expect(page.locator('#srv-offset')).toHaveValue('1.5');
  await expect(page.getByTestId('srv-offset-unit')).toHaveValue('ms');

  // A second server at the same address is refused, in the server's words.
  await page.goto('/admin/servers/new');
  await page.locator('#srv-host').fill('added.e2e.invalid');
  await page.locator('#srv-label').fill('Twin');
  await page.getByRole('button', { name: 'Add server' }).click();
  await expect(page.getByTestId('server-form-error')).toBeVisible();
  await expect(page).toHaveURL(/\/admin\/servers\/new$/);
});

test('servers: edit', async () => {
  await page.goto(serverPath);
  await page.locator('#srv-label').fill('E2E edited');
  // Intervals below 16 s are offered, with the etiquette warning.
  await expect(page.getByTestId('srv-interval-warning')).toHaveCount(0);
  await page.locator('#srv-interval').selectOption('1');
  await expect(page.getByTestId('srv-interval-warning')).toContainText('Only for servers you operate');
  await page.locator('#srv-interval').selectOption('128');
  await expect(page.getByTestId('srv-interval-warning')).toHaveCount(0);
  await page.getByRole('button', { name: 'Save server' }).click();
  await expect(page.getByTestId('server-note')).toHaveText('Server saved.');
  await expect(page.getByTestId('server-title')).toHaveText('E2E edited');
  await expect(page.getByTestId('server-effective-interval')).toContainText('Measured every 128 s');
  await page.getByRole('link', { name: 'Servers', exact: true }).first().click();
  await expect(page.getByTestId('servers-table')).toContainText('E2E edited');
  await expect(page.getByTestId('servers-table')).toContainText('128 s');
});

test('servers: a save based on an old version is refused, with a reload', async () => {
  await page.goto(serverPath);
  await expect(page.locator('#srv-label')).toHaveValue('E2E edited');
  // Someone else (a second tab of the same session) changes the server meanwhile.
  const other = await context.newPage();
  await other.goto(serverPath);
  await other.locator('#srv-description').fill('changed in another tab');
  await other.getByRole('button', { name: 'Save server' }).click();
  await expect(other.getByTestId('server-note')).toHaveText('Server saved.');
  await other.close();

  await page.locator('#srv-description').fill('my own edit');
  const patches: number[] = [];
  page.on('response', (r) => {
    if (r.request().method() === 'PATCH') patches.push(r.status());
  });
  await page.getByRole('button', { name: 'Save server' }).click();
  await expect(page.getByTestId('server-stale')).toContainText('This server was changed by someone else. Reload and try again.');
  expect(patches).toEqual([409]); // sent once, not repeated
  await expect(page.getByRole('button', { name: 'Save server' })).toBeDisabled();
  await page.getByTestId('server-reload').click();
  await expect(page.locator('#srv-description')).toHaveValue('changed in another tab');
  await expect(page.getByTestId('server-stale')).toHaveCount(0);
  await page.locator('#srv-description').fill('');
  await page.getByRole('button', { name: 'Save server' }).click();
  await expect(page.getByTestId('server-note')).toHaveText('Server saved.');
  expect(patches).toEqual([409, 200]);

  // The same for the SNMP block: it is saved against the server's version too.
  const again = await context.newPage();
  await again.goto(serverPath);
  await again.locator('#srv-description').fill('changed again');
  await again.getByRole('button', { name: 'Save server' }).click();
  await expect(again.getByTestId('server-note')).toHaveText('Server saved.');
  await again.close();
  await page.locator('#snmp-community').fill(FAKE_COMMUNITY);
  await page.getByRole('button', { name: 'Set up SNMP' }).click();
  await expect(page.getByTestId('snmp-stale')).toContainText('This server was changed by someone else. Reload and try again.');
  await expect(page.locator('#snmp-community')).toHaveValue('');
  await page.getByTestId('snmp-reload').click();
  await expect(page.locator('#srv-description')).toHaveValue('changed again');
  await expect(page.getByTestId('snmp-stale')).toHaveCount(0);
  await expect(page.getByTestId('snmp-configured')).toHaveText('Not set');
  await page.locator('#srv-description').fill('');
  await page.getByRole('button', { name: 'Save server' }).click();
  await expect(page.getByTestId('server-note')).toHaveText('Server saved.');
});

test('SNMP: write-only credentials, set and not set', async () => {
  await page.goto(serverPath);
  await expect(page.getByTestId('snmp-configured')).toHaveText('Not set');
  const community = page.locator('#snmp-community');
  await expect(community).toHaveValue('');
  await expect(community).toHaveAttribute('type', 'password');

  // Too short: the server's message at the field.
  await community.fill('abc');
  await page.getByRole('button', { name: 'Set up SNMP' }).click();
  await expect(page.getByTestId('snmp-community-error')).toContainText('at least 4 bytes');
  await expect(community).toHaveValue(''); // what was typed is not kept

  await community.fill(FAKE_COMMUNITY);
  await page.getByRole('button', { name: 'Set up SNMP' }).click();
  await expect(page.getByTestId('snmp-note')).toHaveText('SNMP settings saved.');
  await expect(page.getByTestId('snmp-configured')).toHaveText('Set (v2c, polling on)');
  await expect(page.getByTestId('snmp-community-state')).toHaveText('set');
  await expect(community).toHaveValue('');
  await expectNoSecretsOnPage(page);

  // An empty credential keeps the stored one.
  await page.locator('#snmp-interval').fill('120');
  await page.getByRole('button', { name: 'Save SNMP settings' }).click();
  await expect(page.getByTestId('snmp-note')).toBeVisible();
  await page.reload();
  await expect(page.getByTestId('snmp-community-state')).toHaveText('set');
  await expect(page.locator('#snmp-interval')).toHaveValue('120');
  await expect(page.locator('#snmp-community')).toHaveValue('');

  // v3 asks for its own credentials.
  await page.locator('#snmp-version').selectOption('3');
  await page.locator('#snmp-v3-user').fill('e2e-monitor');
  await page.getByRole('button', { name: 'Save SNMP settings' }).click();
  await expect(page.getByTestId('snmp-v3_auth_pass-error').or(page.getByTestId('snmp-v3-auth-pass-error'))).toBeVisible();
  await page.locator('#snmp-v3-auth-pass').fill(FAKE_AUTH_PASS);
  await page.locator('#snmp-v3-priv-pass').fill(FAKE_PRIV_PASS);
  await page.getByRole('button', { name: 'Save SNMP settings' }).click();
  await expect(page.getByTestId('snmp-configured')).toHaveText('Set (v3, polling on)');
  await expect(page.getByTestId('snmp-auth-state')).toHaveText('set');
  await expect(page.getByTestId('snmp-priv-state')).toHaveText('set');
  await expectNoSecretsOnPage(page);
});

test('servers: a new host clears the SNMP credentials, and the page says so', async () => {
  await page.goto(serverPath);
  await expect(page.getByTestId('server-move-warning')).toHaveCount(0);
  await page.locator('#srv-host').fill('moved.e2e.invalid');
  await expect(page.getByTestId('server-move-warning')).toContainText('removes the stored SNMP credentials');
  await page.getByRole('button', { name: 'Save server' }).click();
  await expect(page.getByTestId('server-notice')).toHaveText('SNMP credentials cleared: host changed');
  await expect(page.getByTestId('snmp-auth-state')).toHaveText('not set');
  await expect(page.getByTestId('snmp-configured')).toContainText('polling off');

  // The explicit removal.
  await page.getByTestId('snmp-remove').click();
  await expect(page.getByTestId('confirm-dialog')).toContainText('Remove SNMP from this server?');
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('snmp-configured')).toHaveText('Not set');
  await expect(page.getByTestId('snmp-note')).toContainText('SNMP removed');

  // Set up again (v2c) for the test below.
  await page.locator('#snmp-community').fill(FAKE_COMMUNITY);
  await page.getByRole('button', { name: 'Set up SNMP' }).click();
  await expect(page.getByTestId('snmp-community-state')).toHaveText('set');
});

test('test now: a failure is shown as a failure', async () => {
  test.setTimeout(120_000);
  await page.goto(serverPath);
  await page.getByTestId('test-now').click();
  await expect(page.getByTestId('test-result').or(page.getByTestId('test-error'))).toBeVisible({ timeout: 100_000 });
  // The host does not exist: there must be an NTP failure on screen and no success line.
  await expect(page.getByTestId('test-result')).toBeVisible();
  await expect(page.getByTestId('test-ntp-error')).toBeVisible();
  await expect(page.getByTestId('test-ntp-error')).toContainText('NTP failed');
  await expect(page.getByTestId('test-ntp-ok')).toHaveCount(0);
  // SNMP was configured: it either failed or is reported as unavailable, never as polled fine.
  await expect(page.getByTestId('test-snmp-error').or(page.getByTestId('test-snmp-status'))).toBeVisible();
  const snmpOk = page.getByTestId('test-snmp-status').filter({ hasText: 'Polled in' });
  await expect(snmpOk).toHaveCount(0);
  // The raw result is there, without the community.
  await page.getByText('Raw result').click();
  const raw = (await page.getByTestId('test-raw').textContent()) ?? '';
  expect(JSON.parse(raw)).toMatchObject({ ntp: expect.any(Object), snmp_status: expect.any(String) });
  await expectNoSecretsOnPage(page);
  console.log(`test now: ${(await page.getByTestId('test-ntp-error').textContent())?.trim()} | SNMP: ${(await page.getByTestId('test-snmp-error').or(page.getByTestId('test-snmp-status')).textContent())?.trim()}`);


  // Straight again: the cooldown, in the server's words.
  await page.getByTestId('test-now').click();
  await expect(page.getByTestId('test-error')).toContainText('tested a moment ago');
});

test('device API: write-only password, public groups, a test that fails as such', async () => {
  test.setTimeout(90_000);
  await page.goto(serverPath);
  const panel = page.getByTestId('api-panel');
  await expect(panel.getByTestId('api-configured')).toHaveText('Not set');
  await expect(panel.locator('#api-base-url')).toHaveAttribute('placeholder', /^https:\/\//);
  // No password: refused by the server, at the field.
  await panel.locator('#api-username').fill('e2e-api-reader');
  await panel.getByTestId('api-save').click();
  await expect(panel.getByTestId('api-password-error')).toContainText('required');
  await panel.locator('#api-password').fill(FAKE_API_PASS);
  await panel.getByTestId('api-public-skyplot').uncheck();
  await panel.getByTestId('api-save').click();
  await expect(panel.getByTestId('api-note')).toHaveText('Device API settings saved.');
  await expect(panel.getByTestId('api-configured')).toHaveText('Set (polling on)');
  await expect(panel.getByTestId('api-password-state')).toHaveText('set');
  await expect(panel.getByTestId('api-status')).toContainText('not polled yet');
  await expect(panel.locator('#api-password')).toHaveValue('');
  await page.reload();
  await expect(page.getByTestId('api-public-skyplot')).not.toBeChecked();
  await expect(page.getByTestId('api-public-antenna')).toBeChecked();
  await expect(page.getByTestId('api-public-signal-env')).toBeChecked();
  await expectNoSecretsOnPage(page);

  // The signal environment group: public, the endpoint answers; private, it
  // answers exactly like a server without a device API source.
  const id = serverPath.split('/').pop();
  expect((await page.request.get(`/api/v1/servers/${id}/gnss-env`)).status()).toBe(200);
  await page.getByTestId('api-public-signal-env').uncheck();
  await page.getByTestId('api-save').click();
  await expect(page.getByTestId('api-note')).toHaveText('Device API settings saved.');
  const priv = await page.request.get(`/api/v1/servers/${id}/gnss-env`);
  const none = await page.request.get('/api/v1/servers/2/gnss-env');
  expect(priv.status()).toBe(404);
  expect(await priv.text()).toBe(await none.text());
  expect((await page.request.get(`/api/v1/servers/${id}/device-api/metrics?key=gnss_interference_db`)).status()).toBe(404);
  await page.reload();
  await expect(page.getByTestId('api-public-signal-env')).not.toBeChecked();

  // Test now: the host does not exist, so the device is unreachable.
  await page.getByTestId('api-test').click();
  await expect(page.getByTestId('api-test-failed').or(page.getByTestId('api-test-error'))).toBeVisible({ timeout: 60_000 });
  await expect(page.getByTestId('api-test-failed')).toContainText('unreachable');
  await expect(page.getByTestId('api-test-ok')).toHaveCount(0);
  await expectNoSecretsOnPage(page);

  // Removed with a confirmation.
  await page.getByTestId('api-remove').click();
  await expect(page.getByTestId('confirm-dialog')).toContainText('Remove the device API');
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('api-configured')).toHaveText('Not set');
});

test('settings: comparison mode and the dashboard settings; the public page follows', async () => {
  await page.goto('/admin/settings');
  await page.getByLabel(/Ensemble: against/).check();
  await page.getByRole('button', { name: 'Save comparison mode' }).click();
  await expect(page.getByTestId('comparison-note')).toBeVisible();
  await page.reload();
  await expect(page.getByLabel(/Ensemble: against/)).toBeChecked();
  await page.getByLabel(/Reference: against/).check();
  await page.getByRole('button', { name: 'Save comparison mode' }).click();
  await expect(page.getByTestId('comparison-note')).toBeVisible();

  // A value out of range: the server's message at its field, nothing saved.
  await page.locator('#dash-site_title').fill('E2E Renamed Lab');
  await page.locator('#dash-beep_short_hz').fill('5');
  await page.getByRole('button', { name: 'Save dashboard settings' }).click();
  await expect(page.getByTestId('dash-beep_short_hz-error')).toContainText('want an integer from 100 to 10000');
  await expect(page.locator('#dash-beep_short_hz')).toHaveAttribute('aria-invalid', 'true');

  // The default face must be among the faces offered.
  await page.locator('#dash-beep_short_hz').fill('1000');
  await page.getByTestId('dash-face-digital').uncheck();
  await expect(page.locator('#dash-default_face option[value="digital"]')).toBeDisabled();
  await page.getByRole('button', { name: 'Save dashboard settings' }).click();
  await expect(page.getByTestId('dash-default_face-error')).toContainText('must be one of the enabled faces');
  await page.getByTestId('dash-face-digital').check();

  await page.getByRole('button', { name: 'Save dashboard settings' }).click();
  await expect(page.getByTestId('dashboard-note')).toHaveText('Dashboard settings saved.');

  const pub = await context.newPage();
  await pub.goto('/');
  await expect(pub.getByTestId('brand')).toHaveText('E2E Renamed Lab');
  await expect(pub).toHaveTitle('E2E Renamed Lab');
  // The server added above is public.
  await expect(pub.getByText('E2E edited').first()).toBeVisible();
  await pub.close();
});

test('links and text: add, reorder, preview from the server, delete', async () => {
  await page.goto('/admin/content');
  // The test database comes with some links and texts of its own.
  await expect(page.getByTestId('links-panel')).toBeVisible();
  const before = await page.getByTestId('links-list').locator('> li').count();
  await page.getByTestId('link-add').click();
  await page.locator('#link-title').fill('First link');
  await page.locator('#link-url').fill('ftp://example.org/x');
  await page.getByRole('button', { name: 'Add link' }).click();
  await expect(page.getByTestId('link-url-error')).toContainText('want an absolute http(s) URL');
  await page.locator('#link-url').fill('https://example.org/first');
  await page.getByRole('button', { name: 'Add link' }).click();
  await expect(page.getByTestId('links-note')).toHaveText('Link added.');

  await page.getByTestId('link-add').click();
  await page.locator('#link-title').fill('Second link');
  await page.locator('#link-url').fill('https://example.org/second');
  await page.getByRole('button', { name: 'Add link' }).click();
  const items = page.getByTestId('links-list').locator('> li');
  await expect(items).toHaveCount(before + 2);
  await expect(items.nth(before)).toContainText('First link');
  await expect(items.nth(before + 1)).toContainText('Second link');
  await expect(page.getByRole('button', { name: 'Move Second link down' })).toBeDisabled();
  await page.getByRole('button', { name: 'Move Second link up' }).click();
  await expect(items.nth(before)).toContainText('Second link');
  await expect(items.nth(before + 1)).toContainText('First link');
  await page.reload();
  await expect(page.getByTestId('links-list').locator('> li').nth(before)).toContainText('Second link');

  await page.getByRole('button', { name: 'Edit First link' }).click();
  await page.locator('#link-title').fill('First link, edited');
  await page.getByRole('button', { name: 'Save link' }).click();
  await expect(page.getByTestId('links-list')).toContainText('First link, edited');

  // Text: the preview is the server's rendering; a script in it is dropped.
  await page.getByTestId('text-add').click();
  await page.locator('#text-markdown').fill('## E2E heading\n\nSome **bold** text and [a link](https://example.org/from-preview).\n\n<script>window.__e2e_xss = 1</script>\n\n<img src="x" onerror="window.__e2e_xss = 2">');
  await page.getByTestId('text-preview-button').click();
  const preview = page.getByTestId('text-preview');
  // A link in the preview opens elsewhere and gets nothing of this page.
  const link = preview.locator('a');
  await expect(link).toHaveAttribute('href', 'https://example.org/from-preview');
  await expect(link).toHaveAttribute('target', '_blank');
  await expect(link).toHaveAttribute('rel', 'noopener noreferrer');
  // The preview belongs to the text it was made from: it goes when the text changes.
  await page.locator('#text-markdown').press('End');
  await page.locator('#text-markdown').pressSequentially(' ');
  await expect(preview).toHaveCount(0);
  await page.getByTestId('text-preview-button').click();
  await expect(preview.locator('h2, h3, h4').first()).toHaveText('E2E heading');
  await expect(preview.locator('strong')).toHaveText('bold');
  expect(await preview.locator('script, img').count()).toBe(0);
  expect(await page.evaluate(() => (window as unknown as { __e2e_xss?: number }).__e2e_xss)).toBeUndefined();
  await page.getByRole('button', { name: 'Add text' }).click();
  await expect(page.getByTestId('texts-note')).toHaveText('Text added.');
  await expect(page.getByTestId('texts-list')).toContainText('## E2E heading');

  const pub = await context.newPage();
  await pub.goto('/');
  await expect(pub.getByRole('link', { name: 'Second link' })).toHaveAttribute('href', 'https://example.org/second');
  await expect(pub.getByText('E2E heading')).toBeVisible();
  await pub.close();

  await page.getByRole('button', { name: 'Delete Second link' }).click();
  await expect(page.getByTestId('confirm-dialog')).toContainText('Delete this link?');
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('links-note')).toHaveText('Link deleted.');
  await expect(page.getByTestId('links-list').locator('> li')).toHaveCount(before + 1);
  await expect(page.getByTestId('links-list')).not.toContainText('Second link');
});

test('retention: preview, confirm, floors', async () => {
  await page.goto('/admin/retention');
  const kept = page.getByTestId('retention-kept-ntp_sample');
  await expect(kept).toContainText('90 days');
  await page.getByRole('button', { name: 'Change ntp_sample' }).click();
  await expect(page.locator('#ret-value')).toHaveValue('90d');

  await page.locator('#ret-value').fill('a fortnight');
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.getByTestId('ret-value-error')).toContainText('invalid duration');
  await expect(page.getByTestId('confirm-dialog')).not.toBeVisible();

  // Below the floor of the series: refused with the server's reason.
  await page.locator('#ret-value').fill('1m');
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.getByTestId('ret-value-error')).toBeVisible();
  console.log(`retention floor: ${(await page.getByTestId('ret-value-error').textContent())?.trim()}`);

  // Shortening: the preview says how much goes, and nothing changes before the confirmation.
  await page.locator('#ret-value').fill('40d');
  await page.getByRole('button', { name: 'Preview the change' }).click();
  const dialog = page.getByTestId('confirm-dialog');
  await expect(dialog).toContainText('Shorten the retention and delete data?');
  await expect(page.getByTestId('retention-preview')).toHaveText('ntp_sample: 90 days → 40 days.');
  await expect(page.getByTestId('retention-rows')).toHaveText(/^Up to [\d,]+ rows will be removed: everything older than 40 days\.\s+This cannot be undone\.$/);
  await page.getByTestId('confirm-no').click();
  await expect(dialog).not.toBeVisible();

  // By keyboard: Enter in the field asks for the preview, and the dialog
  // opens on Cancel, so a second Enter (or a held key) cancels. It cannot
  // run through to the deletion.
  await page.locator('#ret-value').focus();
  await page.keyboard.press('Enter');
  await expect(dialog).toBeVisible();
  await expect(page.getByTestId('confirm-no')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(dialog).not.toBeVisible();
  await expect(page.locator('#ret-value')).toBeFocused(); // back where it was
  await page.keyboard.press('Enter');
  await expect(dialog).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog).not.toBeVisible();
  await expect(page.locator('#ret-value')).toBeFocused();
  await page.reload();
  await expect(page.getByTestId('retention-kept-ntp_sample')).toContainText('90 days');

  await page.getByRole('button', { name: 'Change ntp_sample' }).click();
  await page.locator('#ret-value').fill('40d');
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('retention-note')).toHaveText('ntp_sample: now kept 40 days.');
  await expect(page.getByTestId('retention-kept-ntp_sample')).toContainText('40 days');
  await expect(page.getByTestId('retention-kept-ntp_sample')).toContainText('changed');

  // Back to the default: lengthening removes nothing.
  await page.getByRole('button', { name: 'Change ntp_sample' }).click();
  await page.locator('#ret-value').fill('90d');
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.getByTestId('retention-rows')).toHaveText('No data is removed by this change.');
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('retention-kept-ntp_sample')).toContainText('90 days');
});

test('retention: a row count that takes too long is told as such', async () => {
  // The 503 cannot be provoked on the small test database: this one answer is mocked.
  await page.goto('/admin/retention');
  await page.route('**/api/admin/retention', (route) =>
    route.request().method() === 'POST'
      ? route.fulfill({ status: 503, json: { error: 'the operation took too long and was stopped', code: 'timeout' } })
      : route.continue(),
  );
  await page.getByRole('button', { name: 'Change ntp_sample' }).click();
  await page.locator('#ret-value').fill('40d');
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.getByTestId('retention-error')).toContainText('took too long and was stopped; nothing was changed');
  await expect(page.getByTestId('confirm-dialog')).not.toBeVisible();
  await page.unrouteAll({ behavior: 'wait' });

  // A count that could not be made is not shown as zero.
  await page.route('**/api/admin/retention', async (route) => {
    if (route.request().method() !== 'POST') return route.continue();
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), rows_up_to: null } });
  });
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.getByTestId('retention-rows')).toContainText('An unknown number of rows will be removed');
  await page.getByTestId('confirm-no').click();
  await page.unrouteAll({ behavior: 'wait' });

  // Two failures of applying a change, also mocked (they need a second change
  // running at the same moment, or a database failing twice): both are shown
  // in the server's words with the reference of the request.
  let answer: { status: number; json: Record<string, string>; headers?: Record<string, string> } | null = null;
  await page.route('**/api/admin/retention', async (route) => {
    const body = route.request().method() === 'POST' ? route.request().postDataJSON() : null;
    if (body && body.confirm === true && answer) return route.fulfill(answer);
    return route.continue();
  });
  await page.getByRole('button', { name: 'Preview the change' }).click();
  await expect(page.getByTestId('retention-preview')).toBeVisible();
  answer = { status: 409, json: { error: 'another retention change is running', code: 'conflict' }, headers: { 'X-Request-ID': 'e2e-rid-0001' } };
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('confirm-error')).toHaveText('Another retention change is running. Reference: e2e-rid-0001');
  const inconsistent = 'the retention change failed and could not be undone: the stored setting and the policies in force may differ; set the retention again';
  answer = { status: 500, json: { error: inconsistent, code: 'retention_inconsistent', id: 'e2e-rid-0002' } };
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('confirm-error')).toHaveText(`T${inconsistent.slice(1)}. Reference: e2e-rid-0002`);
  await page.getByTestId('confirm-no').click();
  await page.unrouteAll({ behavior: 'wait' });
  await page.reload();
  await expect(page.getByTestId('retention-kept-ntp_sample')).toContainText('90 days');
});

test('retention: a change that gets no answer is not called unreachable', async () => {
  // The server may take minutes over a retention change, and goes on with it
  // whatever the browser does. The page waits longer than the server's own
  // limits (40 s for the preview, 200 s for applying) and then says that the
  // change may still be running. Here the answers never come, and the page's
  // clock is Playwright's, so the waiting takes no time. A page of its own:
  // the clock would otherwise stay installed for the tests that follow.
  const slow = await context.newPage();
  await slow.clock.install();
  let hang: 'preview' | 'apply' | null = null;
  const stuck: (() => void)[] = [];
  await slow.route('**/api/admin/retention', async (route) => {
    const body = route.request().method() === 'POST' ? route.request().postDataJSON() : null;
    const which = body ? (body.confirm === true ? 'apply' : 'preview') : null;
    if (which !== null && which === hang) {
      await new Promise<void>((r) => stuck.push(r)); // never answered
      return route.abort().catch(() => {});
    }
    return route.continue();
  });
  await slow.goto('/admin/retention');
  await slow.getByRole('button', { name: 'Change ntp_sample' }).click();
  await slow.locator('#ret-value').fill('40d');

  hang = 'preview';
  await slow.getByRole('button', { name: 'Preview the change' }).click();
  await expect(slow.getByRole('button', { name: 'Checking…' })).toBeVisible();
  await slow.clock.fastForward(39_000);
  await expect(slow.getByRole('button', { name: 'Checking…' })).toBeVisible(); // still waiting after the old 20 s
  await slow.clock.fastForward(2_000);
  await expect(slow.getByTestId('retention-error')).toHaveText('No answer yet. The change may still be running; reload to see the current state.');
  await expect(slow.getByTestId('confirm-dialog')).not.toBeVisible();

  hang = 'apply';
  await slow.getByRole('button', { name: 'Preview the change' }).click();
  await expect(slow.getByTestId('retention-preview')).toBeVisible();
  await slow.getByTestId('confirm-yes').click();
  await expect(slow.getByTestId('confirm-yes')).toHaveText('Working…');
  await slow.clock.fastForward(199_000);
  await expect(slow.getByTestId('confirm-dialog')).toBeVisible(); // 3 min 19 s in: still waiting
  await slow.clock.fastForward(2_000);
  // The dialog is gone (no second "apply" from it), the state is read again, and the wording is the honest one.
  await expect(slow.getByTestId('confirm-dialog')).not.toBeVisible();
  await expect(slow.getByTestId('retention-unanswered')).toContainText('No answer yet. The change may still be running; reload to see the current state.');
  await expect(slow.getByTestId('retention-unanswered')).not.toContainText('could not be reached');
  await expect(slow.getByTestId('retention-form')).toHaveCount(0);
  await expect(slow.getByTestId('retention-kept-ntp_sample')).toContainText('90 days');
  hang = null;
  for (const r of stuck) r();
  await slow.unrouteAll({ behavior: 'ignoreErrors' });
  await slow.close();
});

test('users: create, disable, enable, unlock, set password, delete; own account protected', async () => {
  test.setTimeout(120_000);
  await page.goto('/admin/users');
  const own = page.getByTestId(`user-row-${USER}`);
  await expect(own).toContainText('(you)');
  await expect(own).toContainText('enabled');

  /** Fills the new-account form; everything secret is emptied by each submit. */
  const fillNew = async (password: string, own: string) => {
    await page.locator('#usr-password').fill(password);
    await page.locator('#usr-repeat').fill(password);
    await page.locator('#usr-own').fill(own);
  };
  await page.getByTestId('user-add').click();
  await page.locator('#usr-username').fill(SECOND_USER);
  await expect(page.locator('#usr-own')).toHaveAttribute('autocomplete', 'current-password');

  // Without one's own password nothing is sent.
  await fillNew(SECOND_PASSWORD, '');
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByTestId('usr-own-error')).toHaveText('Enter your own password to confirm.');

  // A wrong one is refused at the prompt. It is not a lost session.
  await fillNew(SECOND_PASSWORD, 'not-my-password-at-all');
  await pace();
  const refused = page.waitForResponse((r) => r.url().endsWith('/api/admin/users') && r.request().method() === 'POST');
  await page.getByRole('button', { name: 'Create account' }).click();
  expect((await refused).status()).toBe(401);
  await expect(page.getByTestId('usr-own-error')).toHaveText('Your own password was not accepted.');
  await expect(page.locator('#usr-own')).toHaveAttribute('aria-invalid', 'true');
  await expect(page.getByTestId('admin-user')).toHaveText(USER);
  await expect(page.getByTestId('admin-login')).toHaveCount(0);
  await expect(page).toHaveURL(/\/admin\/users$/);
  for (const id of ['#usr-password', '#usr-repeat', '#usr-own']) await expect(page.locator(id)).toHaveValue('');
  await expect(page.getByTestId(`user-row-${SECOND_USER}`)).toHaveCount(0);

  await fillNew('short', PASSWORD);
  await pace();
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByTestId('usr-password-error')).toContainText('at least 15 characters');
  await expect(page.locator('#usr-password')).toHaveValue('');

  await fillNew(SECOND_PASSWORD, PASSWORD);
  await pace();
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByTestId('users-note')).toContainText(`Account ${SECOND_USER} created.`);
  const second = page.getByTestId(`user-row-${SECOND_USER}`);
  await expect(second).toContainText('must change password');
  await expectNoSecretsOnPage(page);

  // The same name again is refused.
  await page.getByTestId('user-add').click();
  await page.locator('#usr-username').fill(SECOND_USER);
  await fillNew(SECOND_PASSWORD, PASSWORD);
  await pace();
  await page.getByRole('button', { name: 'Create account' }).click();
  await expect(page.getByTestId('user-form-error')).toBeVisible();
  await page.getByRole('button', { name: 'Cancel' }).first().click();

  await page.getByRole('button', { name: `Disable ${SECOND_USER}` }).click();
  await expect(second).toContainText('disabled');
  await page.getByRole('button', { name: `Enable ${SECOND_USER}` }).click();
  await expect(second).toContainText('enabled');

  await page.getByRole('button', { name: `Set password of ${SECOND_USER}` }).click();
  await page.locator('#usrpw-password').fill(`${SECOND_PASSWORD}-2`);
  await page.locator('#usrpw-repeat').fill(`${SECOND_PASSWORD}-2`);
  await page.locator('#usrpw-own').fill(PASSWORD);
  await pace();
  await page.getByRole('button', { name: 'Set password', exact: true }).click();
  await expect(page.getByTestId('users-note')).toContainText(`Password of ${SECOND_USER} set.`);

  // Locked: no account of this run is locked (that takes 50 failed sign-ins),
  // so the list and the answer to "enable" are given the locked state here;
  // the unlock request itself goes to the real server.
  await expect(second.getByTestId('user-locked')).toHaveCount(0);
  const STILL_LOCKED = 'the account is enabled but still locked; unlock it to let it sign in';
  await page.route('**/api/admin/users', async (route) => {
    if (route.request().method() !== 'GET') return route.continue();
    const res = await route.fetch();
    const body = await res.json();
    for (const u of body.users) if (u.username === SECOND_USER) Object.assign(u, { locked: true, disabled: true });
    await route.fulfill({ response: res, json: body });
  });
  await page.route('**/api/admin/users/*/enable', async (route) => {
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), locked: true, notice: STILL_LOCKED } });
  });
  await page.reload();
  await expect(second.getByTestId('user-locked')).toHaveText('locked');
  await page.getByRole('button', { name: `Enable ${SECOND_USER}` }).click();
  await expect(page.getByTestId('users-notice')).toHaveText(STILL_LOCKED);
  await page.getByRole('button', { name: `Unlock ${SECOND_USER}` }).click();
  await expect(page.getByTestId('confirm-dialog')).toContainText(`Unlock the account ${SECOND_USER}?`);
  const unlocked = page.waitForResponse((r) => /\/api\/admin\/users\/\d+\/unlock$/.test(r.url()) && r.request().method() === 'POST');
  await page.getByTestId('confirm-yes').click();
  expect((await unlocked).status()).toBe(200);
  await expect(page.getByTestId('users-note')).toHaveText(`Account ${SECOND_USER} unlocked.`);
  await page.unrouteAll({ behavior: 'wait' });
  await page.reload();
  await expect(second.getByTestId('user-locked')).toHaveCount(0);

  // One's own account cannot be disabled or deleted: the server's refusal is shown.
  await page.getByRole('button', { name: `Disable ${USER}` }).click();
  await expect(page.getByTestId('users-error')).toHaveText('Not allowed on your own account.');
  await expect(own).toContainText('enabled');
  await page.getByRole('button', { name: `Delete ${USER}` }).click();
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('confirm-error')).toHaveText('Not allowed on your own account.');
  await page.getByTestId('confirm-no').click();

  await page.getByRole('button', { name: `Delete ${SECOND_USER}` }).click();
  await expect(page.getByTestId('confirm-dialog')).toContainText(`Delete the account ${SECOND_USER}?`);
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('users-note')).toHaveText(`Account ${SECOND_USER} deleted.`);
  await expect(second).toHaveCount(0);
});

test('audit log: the actions above, filters, a readable diff without secrets', async () => {
  await page.goto('/admin/audit');
  const rows = page.getByTestId('audit-row');
  await expect(rows.first()).toBeVisible();
  // Newest first: the user deletion is on top.
  await expect(rows.first()).toHaveAttribute('data-action', 'user.delete');

  const actions = async () => rows.evaluateAll((els) => els.map((e) => e.getAttribute('data-action')));
  await page.locator('#aud-action').fill('server.*');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect.poll(async () => (await actions()).every((a) => a?.startsWith('server.'))).toBe(true);
  const seen = new Set(await actions());
  for (const a of ['server.create', 'server.update', 'server.snmp.set', 'server.snmp.remove', 'server.test']) expect(seen, a).toContain(a);

  // The credentials appear in a diff only as the marker.
  await page.locator('#aud-action').fill('server.snmp.set');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect.poll(async () => new Set(await actions()).size).toBe(1);
  // Every SNMP change of this run, opened: the stored credentials never appear.
  const closed = rows.getByRole('button', { name: 'Changes' });
  while ((await closed.count()) > 0) await closed.first().click();
  const diffs = page.getByTestId('audit-diff');
  await expect(diffs.first()).toBeVisible();
  await expect(page.getByTestId('audit-detail').first()).toContainText('Client address');
  const diffText = (await diffs.allTextContents()).join(' | ').replace(/\s+/g, ' ');
  console.log(`audit diffs of server.snmp.set: ${diffText.slice(0, 600)}`);
  expect(diffText).toMatch(/community|v3_auth_pass/);
  await expectNoSecretsOnPage(page);

  // A changed secret is the marker and nothing else.
  await page.locator('#aud-action').fill('user.set_password');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect.poll(async () => [...new Set(await actions())]).toEqual(['user.set_password']);
  await rows.first().getByRole('button', { name: 'Changes' }).click();
  await expect(page.getByTestId('audit-diff').first()).toContainText('<changed>');
  // The request and its outcome are one row; the details name the request.
  await expect(rows).toHaveCount(1);
  await expect(rows.first().getByTestId('audit-result')).toHaveText('success');
  await expect(page.getByTestId('audit-request-id')).toHaveText(/\S{8,}/);
  await expect(page.getByTestId('audit-requested-at')).toHaveText(/^20\d\d-/);
  await expect(page.getByTestId('audit-count')).toHaveText('2 entries loaded, 1 rows.');

  for (const [action, text] of [['dashboard.set', 'E2E Renamed Lab'], ['retention.set', 'ntp_sample'], ['user.create', SECOND_USER], ['link.create', 'link:']]) {
    await page.locator('#aud-action').fill(action);
    await page.getByRole('button', { name: 'Show' }).click();
    await expect.poll(async () => [...new Set(await actions())]).toEqual([action]);
    // The newest entry of each is the successful one; its row or its changes name the object.
    await rows.first().getByRole('button').click();
    await expect(page.getByTestId('audit-table')).toContainText(text);
  }

  // Result and actor filters; an actor that never was gives the empty state.
  await page.locator('#aud-action').fill('');
  await page.locator('#aud-result').selectOption('failure');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(rows.first()).toContainText('failure');
  expect(await rows.filter({ hasText: 'success' }).count()).toBe(0);
  // The entries written before a change is tried can be asked for on their own.
  await page.locator('#aud-result').selectOption('requested');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(rows.first().getByTestId('audit-result')).toHaveText('requested');
  expect(await rows.getByTestId('audit-result').filter({ hasNotText: 'requested' }).count()).toBe(0);
  await page.locator('#aud-result').selectOption('');
  await page.locator('#aud-actor').fill('nobody-at-all');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(page.getByTestId('audit-empty')).toBeVisible();

  // A time range in the future is empty too; clearing brings everything back, page by page.
  await page.locator('#aud-actor').fill('');
  await page.locator('#aud-from').fill('2099-01-01T00:00');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(page.getByTestId('audit-empty')).toBeVisible();
  await page.getByRole('button', { name: 'Clear filters' }).click();
  await expect(page.getByTestId('audit-count')).toContainText('50 entries loaded');
  const firstPage = await rows.count();
  expect(firstPage).toBeGreaterThan(20);
  expect(firstPage).toBeLessThan(50); // requests and outcomes are paired
  // At most one request is cut from its outcome by the page boundary.
  expect(await rows.getByTestId('audit-result').filter({ hasText: 'requested' }).count()).toBeLessThanOrEqual(1);
  await page.getByTestId('audit-more').click();
  await expect(page.getByTestId('audit-count')).toContainText('100 entries loaded');
  expect(await rows.count()).toBeGreaterThan(firstPage);
});

test('settings: device alarms can be hidden from the public dashboard', async () => {
  await page.goto('/admin/settings');
  const box = page.getByTestId('dash-show_alarms_public');
  await expect(box).toBeChecked(); // shown by default
  await box.uncheck();
  await page.getByRole('button', { name: 'Save dashboard settings' }).click();
  await expect(page.getByTestId('dashboard-note')).toHaveText('Dashboard settings saved.');
  await page.reload();
  await expect(page.getByTestId('dash-show_alarms_public')).not.toBeChecked();

  // Server 1's device has pending alarms (seed.sql): none is shown.
  const pub = await context.newPage();
  await pub.goto('/');
  const snmp = pub.getByTestId('card-1').getByTestId('snmp');
  await expect(snmp.getByTestId('ntp-state')).toBeVisible();
  await expect(snmp.getByTestId('alarm-count')).toHaveCount(0);
  await snmp.getByTestId('device-toggle').click();
  await expect(snmp.getByTestId('temp')).toBeVisible();
  await expect(snmp.getByTestId('alarms')).toHaveCount(0);
  await expect(snmp.getByTestId('alarm')).toHaveCount(0);
  const api = await pub.request.get('/api/v1/servers/1/snmp');
  expect(await api.text()).not.toContain('pending alarms');
  await pub.close();

  // Shown again.
  await page.getByTestId('dash-show_alarms_public').check();
  await page.getByRole('button', { name: 'Save dashboard settings' }).click();
  await expect(page.getByTestId('dashboard-note')).toHaveText('Dashboard settings saved.');
});

test('health: host clock, timestamps, network mode, hardware timestamping, events', async () => {
  await page.goto('/admin/health');
  await expect(page.getByTestId('health-clock')).toBeVisible();
  await expect(page.getByTestId('health-timestamping')).toContainText('Transmit timestamp (T1)');
  await expect(page.getByTestId('health-network-mode')).not.toBeEmpty();
  await expect(page.getByTestId('health-hwts')).toContainText('— not used in this version');
  await expect(page.getByTestId('health-hwts')).toContainText(/supported|not supported|unknown/);
  for (const id of ['health-backoff', 'health-kod', 'health-snmp']) await expect(page.getByTestId(id)).toBeVisible();
  console.log(`health: ${(await page.getByTestId('health-hwts').textContent())?.replace(/\s+/g, ' ').trim()}`);
});

test('health: a back-off is reset after a confirmation', async () => {
  // No server of the test stack is under a back-off (nothing is probed), so
  // the list is given one here; the reset itself goes to the real server.
  const id = serverPath.split('/').pop()!;
  await page.route('**/api/admin/health', async (route) => {
    const res = await route.fetch();
    const body = await res.json();
    body.backed_off = [{ id: Number(id), label: 'E2E edited', backoff_mult: 4, state: 'active', effective_interval_s: 512 }];
    await route.fulfill({ response: res, json: body });
  });
  await page.goto('/admin/health');
  await page.getByRole('button', { name: 'Reset the back-off of E2E edited' }).click();
  await expect(page.getByTestId('confirm-dialog')).toContainText('Reset the back-off of E2E edited?');
  const posted = page.waitForResponse((r) => r.url().endsWith(`/api/admin/servers/${id}/rate-reset`) && r.request().method() === 'POST');
  await page.getByTestId('confirm-yes').click();
  expect((await posted).status()).toBe(200);
  await expect(page.getByTestId('health-note')).toContainText('Back-off of E2E edited reset');
  await page.unrouteAll({ behavior: 'wait' });
});

test('graphs: add, preview while private, publish to the gallery, stale save, rename, delete', async () => {
  test.setTimeout(120_000);
  await page.goto('/admin/graphs');
  // The seeded definitions: public ones link to their image, a private one says it is not served.
  await expect(page.getByTestId('graph-row-lab-offset')).toContainText('/graph/lab-offset.png');
  await expect(page.getByTestId('graph-row-lab-offset').locator('td').nth(5)).toHaveText('yes');
  await expect(page.getByTestId('graph-row-private-graph')).toContainText('not served: not public');
  await expect(page.getByTestId('graph-row-private-graph')).toContainText('Meinberg LANTIME');

  // A new one; the server names every field it does not accept, in its own words.
  await page.getByTestId('graph-add').click();
  await expect(page).toHaveURL(/\/admin\/graphs\/new$/);
  await page.getByRole('button', { name: 'Add graph' }).click();
  await expect(page.getByTestId('gr-slug-error')).toContainText('a-z, 0-9 and -');
  await expect(page.getByTestId('gr-servers-error')).toContainText('want 1 to 16 servers');
  await expect(page.locator('#gr-slug')).toHaveAttribute('aria-invalid', 'true');

  // A type that needs SNMP, with a server that has none: the picker says so, and so does the server.
  await page.locator('#gr-slug').fill('e2e-graph');
  await page.locator('#gr-type').selectOption('temperature');
  await expect(page.getByTestId('graph-servers')).toContainText('no SNMP');
  await page.getByTestId('graph-server-3').check();
  await page.getByRole('button', { name: 'Add graph' }).click();
  await expect(page.getByTestId('gr-servers-error')).toContainText('needs servers with an SNMP target');
  await expect(page.getByTestId('gr-slug-error')).toHaveCount(0);
  // Stability takes exactly one server: radio buttons.
  await page.locator('#gr-type').selectOption('stability');
  await expect(page.getByTestId('graph-server-3')).toHaveAttribute('type', 'radio');
  await page.getByTestId('graph-server-1').check();
  await expect(page.getByTestId('graph-server-3')).not.toBeChecked();
  // A comparison of the reference alone is refused by the server.
  await page.locator('#gr-type').selectOption('comparison');
  await page.getByTestId('graph-server-1').uncheck();
  await page.getByTestId('graph-server-2').check();
  await expect(page.getByTestId('graph-servers')).toContainText('reference');
  await page.getByRole('button', { name: 'Add graph' }).click();
  await expect(page.getByTestId('gr-servers-error')).toContainText('at least one server that is not the reference');

  await page.locator('#gr-type').selectOption('offset');
  await page.getByTestId('graph-server-1').check();
  await page.locator('#gr-title').fill('E2E graph');
  await page.getByRole('button', { name: 'Add graph' }).click();
  await expect(page).toHaveURL(/\/admin\/graphs\/e2e-graph$/);
  await expect(page.getByTestId('graph-note')).toHaveText('Graph e2e-graph added.');
  await expect(page.getByTestId('graph-title')).toHaveText('E2E graph');
  await expect(page.getByTestId('graph-visibility')).toHaveText('not public');

  // Not public yet: the preview is the admin-only image; the public address and the gallery do not know the graph.
  const preview = page.getByTestId('graph-preview');
  await expect(page.getByTestId('graph-preview-box')).toHaveAttribute('data-state', 'ok', { timeout: 30_000 });
  expect(await preview.evaluate((img: HTMLImageElement) => [img.naturalWidth, img.naturalHeight])).toEqual([800, 400]);
  expect(await preview.getAttribute('src')).toMatch(/^\/api\/admin\/graphs\/e2e-graph\/preview\.png\?theme=dark&w=800&h=400&v=[0-9a-f]{16}$/);
  const img = await page.request.get('/api/admin/graphs/e2e-graph/preview.png?theme=light');
  expect(img.status()).toBe(200);
  expect(img.headers()['content-type']).toBe('image/png');
  expect(img.headers()['cache-control']).toBe('no-store');
  expect(img.headers()['x-content-type-options']).toBe('nosniff');
  expect(img.headers()['content-security-policy']).toContain("frame-ancestors 'none'");
  expect(img.headers()['cross-origin-resource-policy'] ?? '').not.toBe('cross-origin');
  expect(img.headers()['etag']).toBeUndefined();
  expect((await img.body()).subarray(1, 4).toString()).toBe('PNG');
  // Without the session there is no preview.
  const anon = await page.context().browser()!.newContext({ ignoreHTTPSErrors: true });
  const base = new URL(page.url()).origin;
  expect((await anon.request.get(`${base}/api/admin/graphs/e2e-graph/preview.png`)).status()).toBe(401);
  expect((await anon.request.get(`${base}/graph/e2e-graph.png`)).status()).toBe(404);
  const listed = async () => ((await (await anon.request.get(`${base}/api/v1/graphs`)).json()) as { slug: string }[]).map((g) => g.slug);
  expect(await listed()).not.toContain('e2e-graph');
  await expect(page.getByTestId('graph-not-embeddable')).toContainText('/graph/e2e-graph.png');
  // A bad parameter is the API's JSON error, not a broken image without a reason.
  const bad = await page.request.get('/api/admin/graphs/e2e-graph/preview.png?w=1');
  expect(bad.status()).toBe(400);
  expect(((await bad.json()) as { code: string }).code).toBe('bad_request');

  // Publish: the snippet appears, the public address serves the image, the gallery lists it.
  await page.getByTestId('gr-public').check();
  await page.getByRole('button', { name: 'Save graph' }).click();
  await expect(page.getByTestId('graph-note')).toHaveText('Graph saved.');
  await expect(page.getByTestId('graph-visibility')).toHaveText('public');
  await expect(page.getByTestId('graph-snippet')).toHaveValue(new RegExp(`^<img src="${base}/graph/e2e-graph\\.png\\?range=24h&amp;w=800&amp;h=400&amp;theme=dark" width="800" height="400" alt="E2E graph">$`));
  // The definition changed, so the preview is fetched again under its new version.
  await expect(page.getByTestId('graph-preview-box')).toHaveAttribute('data-state', 'ok', { timeout: 30_000 });
  const pub = await anon.request.get(`${base}/graph/e2e-graph.png`);
  expect(pub.status()).toBe(200);
  expect(pub.headers()['content-type']).toBe('image/png');
  expect(pub.headers()['cross-origin-resource-policy']).toBe('cross-origin');
  expect(await listed()).toContain('e2e-graph');
  const gallery = await context.newPage();
  await gallery.goto('/graphs');
  await expect(gallery.getByTestId('graph-e2e-graph')).toContainText('E2E graph');
  await expect(gallery.getByTestId('preview-box-e2e-graph')).toHaveAttribute('data-state', 'ok', { timeout: 30_000 });
  await gallery.close();

  // Someone else (a second tab) changes the graph; this tab's save and rename are refused until it reloads.
  const other = await context.newPage();
  await other.goto('/admin/graphs/e2e-graph');
  await other.locator('#gr-title').fill('Changed in another tab');
  await other.getByRole('button', { name: 'Save graph' }).click();
  await expect(other.getByTestId('graph-note')).toHaveText('Graph saved.');
  await other.close();
  await page.locator('#gr-range').selectOption('7d');
  await page.getByRole('button', { name: 'Save graph' }).click();
  await expect(page.getByTestId('graph-stale')).toContainText('This graph was changed by someone else. Reload and try again.');
  await expect(page.getByRole('button', { name: 'Save graph' })).toBeDisabled();
  await page.locator('#gr-new-slug').fill('e2e-renamed');
  await page.getByTestId('graph-rename').click();
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('graph-rename-stale')).toBeVisible();
  await expect(page).toHaveURL(/\/admin\/graphs\/e2e-graph$/);
  await page.getByTestId('graph-reload').click();
  await expect(page.locator('#gr-title')).toHaveValue('Changed in another tab');
  await expect(page.locator('#gr-range')).toHaveValue('24h');
  await expect(page.getByTestId('graph-stale')).toHaveCount(0);
  await expect(page.getByTestId('graph-rename-stale')).toHaveCount(0);
  await page.locator('#gr-title').fill('E2E graph');
  await page.getByRole('button', { name: 'Save graph' }).click();
  await expect(page.getByTestId('graph-note')).toHaveText('Graph saved.');

  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await expect(page.getByTestId('graph-preview-box')).toHaveAttribute('data-state', 'ok', { timeout: 30_000 });
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(overflow, `graph at ${width}px overflows by ${overflow}px`).toBeLessThanOrEqual(0);
    await page.screenshot({ path: `${SHOT_DIR}/admin-6-graph-dark-${width}.png`, fullPage: true });
  }
  await page.setViewportSize({ width: 1280, height: 720 });

  // Rename: the warning before, the confirmation, the server's warning after; the old address is gone.
  await expect(page.getByTestId('graph-rename-warning')).toContainText('/graph/e2e-graph.png answers “not found” at once');
  await page.locator('#gr-new-slug').fill('Not A Slug');
  await page.getByTestId('graph-rename').click();
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('gr-new-slug-error')).toContainText('a-z, 0-9 and -');
  await page.locator('#gr-new-slug').fill('lab-offset');
  await page.getByTestId('graph-rename').click();
  await page.getByTestId('confirm-yes').click();
  await expect(page.getByTestId('gr-new-slug-error')).toContainText('already exists');
  await page.locator('#gr-new-slug').fill('e2e-renamed');
  await page.getByTestId('graph-rename').click();
  await expect(page.getByTestId('confirm-dialog')).toContainText('Rename e2e-graph to e2e-renamed?');
  await expect(page.getByTestId('confirm-dialog')).toContainText('stop working at once');
  await page.getByTestId('confirm-yes').click();
  await expect(page).toHaveURL(/\/admin\/graphs\/e2e-renamed$/);
  await expect(page.getByTestId('graph-note')).toHaveText('Graph e2e-graph renamed to e2e-renamed.');
  await expect(page.getByTestId('graph-notice')).toContainText('Embeds of the old URL /graph/e2e-graph.png no longer work');
  await expect(page.getByTestId('graph-preview-box')).toHaveAttribute('data-state', 'ok', { timeout: 30_000 });
  expect((await anon.request.get(`${base}/graph/e2e-graph.png`)).status()).toBe(404);
  expect((await anon.request.get(`${base}/graph/e2e-renamed.png`)).status()).toBe(200);
  await page.goto('/admin/graphs/e2e-graph');
  await expect(page.getByRole('heading', { name: 'Graph not found' })).toBeVisible();

  await page.goto('/admin/graphs');
  await expect(page.getByTestId('graph-row-e2e-renamed')).toContainText('Reference, Meinberg LANTIME');
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
    expect(overflow, `graphs at ${width}px overflows by ${overflow}px`).toBeLessThanOrEqual(0);
    await page.screenshot({ path: `${SHOT_DIR}/admin-6-graphs-dark-${width}.png`, fullPage: true });
  }
  await page.setViewportSize({ width: 1280, height: 720 });

  // Delete, after a confirmation that can be cancelled.
  await page.goto('/admin/graphs/e2e-renamed');
  await page.getByTestId('graph-delete').click();
  await expect(page.getByTestId('confirm-dialog')).toContainText('Delete e2e-renamed?');
  await page.getByRole('button', { name: 'Cancel' }).last().click();
  await expect(page.getByTestId('graph-title')).toBeVisible();
  await page.getByTestId('graph-delete').click();
  await page.getByTestId('confirm-yes').click();
  await expect(page).toHaveURL(/\/admin\/graphs$/);
  await expect(page.getByTestId('graphs-note')).toHaveText('Graph e2e-renamed deleted.');
  await expect(page.getByTestId('graph-row-e2e-renamed')).toHaveCount(0);
  expect((await anon.request.get(`${base}/graph/e2e-renamed.png`)).status()).toBe(404);
  expect(await listed()).toEqual(['lab-offset', 'lab-stability']);
  await anon.close();

  // The changes are in the audit log, the rename with both slugs.
  await page.goto('/admin/audit');
  await page.locator('#aud-action').fill('graph.*');
  await page.getByRole('button', { name: 'Show' }).click();
  await expect(page.getByTestId('audit-table')).toContainText('graph.rename');
  await expect(page.getByTestId('audit-table')).toContainText('graph:e2e-renamed');
});

test('screenshots of every page, dark, 1440, 768 and 390 px', async () => {
  test.setTimeout(180_000);
  const shots: [string, string, (p: Page) => Promise<void>][] = [
    ['overview', '/admin', (p) => expect(p.getByTestId('admin-overview')).toBeVisible()],
    ['servers', '/admin/servers', (p) => expect(p.getByTestId('servers-table')).toBeVisible()],
    ['server-new', '/admin/servers/new', (p) => expect(p.locator('#srv-host')).toBeVisible()],
    ['graphs', '/admin/graphs', (p) => expect(p.getByTestId('graphs-table')).toBeVisible()],
    ['server', serverPath, (p) => expect(p.getByTestId('snmp-form')).toBeVisible()],
    ['settings', '/admin/settings', (p) => expect(p.getByTestId('dashboard-form')).toBeVisible()],
    ['content', '/admin/content', (p) => expect(p.getByTestId('texts-list')).toBeVisible()],
    ['retention', '/admin/retention', (p) => expect(p.getByTestId('retention-table')).toBeVisible()],
    ['users', '/admin/users', (p) => expect(p.getByTestId('users-table')).toBeVisible()],
    ['audit', '/admin/audit', (p) => expect(p.getByTestId('audit-table')).toBeVisible()],
    ['health', '/admin/health', (p) => expect(p.getByTestId('health-timestamping')).toBeVisible()],
    ['account', '/admin/account', (p) => expect(p.getByTestId('account-sessions')).toBeVisible()],
  ];
  for (const width of [1440, 768, 390]) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    for (const [name, path, ready] of shots) {
      await page.goto(path);
      await ready(page);
      if (name === 'audit') {
        await page.getByTestId('audit-row').first().getByRole('button').click();
        await expect(page.getByTestId('audit-request-id')).toBeVisible();
      }
      if (name === 'server') {
        // With a test result and its raw form open.
        await page.waitForTimeout(10_500); // past the 10 s cooldown of the previous test of this server
        await page.getByTestId('test-now').click();
        await expect(page.getByTestId('test-result').or(page.getByTestId('test-error'))).toBeVisible({ timeout: 60_000 });
        if (await page.getByTestId('test-result').isVisible()) await page.getByText('Raw result').click();
      }
      if (width === 390 && (name === 'servers' || name === 'graphs' || name === 'retention')) {
        const wrap = page.locator('.adm-table-wrap').first();
        expect(await wrap.evaluate((el) => el.scrollWidth - el.clientWidth), `${name} table scrolls sideways`).toBeLessThanOrEqual(0);
      }
      if (width === 390) {
        // Primary controls are at least 44 px tall on phones (inline text links excepted).
        const small = await page.evaluate(() => {
          const out: string[] = [];
          for (const el of document.querySelectorAll<HTMLElement>('main button, main select, main input:not([type=hidden]), header button')) {
            const r = (el instanceof HTMLInputElement && (el.type === 'checkbox' || el.type === 'radio') ? (el.closest('label') ?? el) : el).getBoundingClientRect();
            if (r.width === 0 || r.height === 0 || el.closest('p, .adm-msg, dialog, .adm-offscreen')) continue;
            if (r.height < 43.5) out.push(`${el.tagName.toLowerCase()} "${(el.textContent ?? '').trim().slice(0, 24)}" ${Math.round(r.height)} px`);
          }
          return out;
        });
        expect(small, `${name}: controls under 44 px`).toEqual([]);
      }
      if (width === 390 && (name === 'users' || name === 'audit')) {
        // Stacked: every value is on screen with its label, nothing scrolls sideways.
        const wrap = page.locator('.adm-table-wrap').first();
        expect(await wrap.evaluate((el) => el.scrollWidth - el.clientWidth), `${name} table scrolls sideways`).toBeLessThanOrEqual(0);
        const cell = wrap.locator('tbody tr').first().locator('td').nth(1);
        expect(await cell.evaluate((el) => getComputedStyle(el).display)).toBe('grid');
        expect(await cell.evaluate((el) => getComputedStyle(el, '::before').content)).toMatch(/State|Actor/);
      }
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      expect(overflow, `${name} at ${width}px overflows by ${overflow}px`).toBeLessThanOrEqual(0);
      await page.screenshot({ path: `${SHOT_DIR}/admin-5b-${name}-dark-${width}.png`, fullPage: true });
    }
  }
  await page.setViewportSize({ width: 1280, height: 720 });
});

test('admin navigation: a section column from 1100 px, a menu below', async () => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/admin');
  await expect(page.getByRole('navigation', { name: 'Admin sections' })).toBeVisible();
  await expect(page.getByTestId('menu-toggle')).toBeHidden();
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.getByRole('navigation', { name: 'Admin sections' })).toBeHidden();
  const header = page.locator('header.topbar');
  expect((await header.boundingBox())!.height).toBeLessThan(64);
  await page.getByTestId('menu-toggle').click();
  const nav = page.getByRole('navigation', { name: 'Admin', exact: true });
  await expect(nav).toBeVisible();
  for (const a of await nav.getByRole('link').all()) expect((await a.boundingBox())!.height).toBeGreaterThanOrEqual(44);
  await expect(page.getByTestId('admin-logout')).toBeVisible();
  await nav.getByRole('link', { name: 'Health' }).click();
  await expect(page).toHaveURL(/\/admin\/health$/);
  await expect(nav).toBeHidden();
  await page.setViewportSize({ width: 1280, height: 720 });
});

test('clean up: delete the server with a confirmation, restore the title', async () => {
  await page.goto(serverPath);
  // The dialog opens on Cancel: Enter cancels, and so does Escape; the focus
  // returns to the button that opened it.
  const del = page.getByTestId('server-delete');
  await del.focus();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('confirm-dialog')).toContainText('Delete E2E edited?');
  await expect(page.getByTestId('confirm-no')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('confirm-dialog')).not.toBeVisible();
  await expect(del).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(page.getByTestId('confirm-dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByTestId('confirm-dialog')).not.toBeVisible();
  await expect(del).toBeFocused();
  await expect(page.getByTestId('server-title')).toBeVisible();
  await page.reload();
  await expect(page.getByTestId('server-title')).toHaveText('E2E edited'); // nothing was deleted
  await page.getByTestId('server-delete').click();
  await page.getByTestId('confirm-yes').click();
  await expect(page).toHaveURL(/\/admin\/servers$/);
  await expect(page.getByTestId('servers-note')).toHaveText('Server E2E edited deleted.');
  await expect(page.getByTestId('servers-table')).not.toContainText('E2E edited');
  await page.goto(serverPath);
  await expect(page.getByRole('heading', { name: 'Server not found' })).toBeVisible();

  await page.goto('/admin/settings');
  await page.locator('#dash-site_title').fill('E2E Time Lab');
  await page.getByRole('button', { name: 'Save dashboard settings' }).click();
  await expect(page.getByTestId('dashboard-note')).toBeVisible();
});

test('no Content Security Policy violation on any management page', async () => {
  console.log(`CSP violations on the management pages: ${violations.length === 0 ? 'none' : ''}`);
  for (const line of summariseCSP(violations)) console.log(`  ${line}`);
  expect(violations).toEqual([]);
});
