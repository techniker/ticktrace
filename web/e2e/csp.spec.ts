import { expect, test } from '@playwright/test';
import { summariseCSP, watchCSP } from './helpers';

// The Content Security Policy is enforced (the default; the Report-Only
// switch is for debugging). This run checks the headers and that the public
// pages cause no violation at all. The inline theme script is allowed by its
// hash. The admin pages are covered by admin.spec.ts and admin-shots.spec.ts.

const POLICY =
  /^default-src 'none'; script-src 'self' 'sha256-[A-Za-z0-9+/]{43}='; style-src 'self'; img-src 'self'; font-src 'self'; connect-src 'self'; manifest-src 'self'; base-uri 'none'; form-action 'self'; object-src 'none'; frame-ancestors 'self'$/;

test('public routes carry the enforced CSP and the common headers', async ({ request }) => {
  for (const path of ['/', '/server/1', '/api/v1/servers', '/assets/licences/index.txt']) {
    const res = await request.get(path);
    const h = res.headers();
    expect(h['content-security-policy'], path).toMatch(POLICY);
    expect(h['content-security-policy-report-only'], path).toBeUndefined();
    expect(h['x-frame-options'], path).toBeUndefined();
    expect(h['x-content-type-options'], path).toBe('nosniff');
    expect(h['referrer-policy'], path).toBe('strict-origin-when-cross-origin');
    expect(h['permissions-policy'], path).toContain('camera=()');
    expect(h['strict-transport-security'], path).toBeUndefined();
  }
  // Unhashed files under /assets/ are not immutable.
  const lic = await request.get('/assets/licences/index.txt');
  expect(lic.headers()['cache-control']).toBe('public, max-age=3600');
});

test('the public pages cause no violation of the enforced policy', async ({ context, page }) => {
  const violations = await watchCSP(context);
  const consoleCSP: string[] = [];
  page.on('console', (m) => {
    if (/Content Security Policy|Content-Security-Policy/i.test(m.text())) consoleCSP.push(`${m.type()}: ${m.text()}`);
  });
  for (const path of [
    '/',
    '/compare',
    '/server/1',
    '/server/2',
    '/clock/digital',
    '/clock/analog',
    '/clock/led?theme=light',
  ]) {
    await page.goto(path);
    await expect(page.locator('#app')).not.toBeEmpty();
    await page.waitForLoadState('networkidle');
    await page.waitForTimeout(1500);
  }
  // The pre-paint theme script ran (allowed by hash): a stored choice is applied before the app starts.
  await page.addInitScript(() => localStorage.setItem('ticktrace.theme', 'light'));
  await page.goto('/');
  expect(await page.evaluate(() => document.documentElement.getAttribute('data-theme'))).toBe('light');

  console.log(`CSP violations on the public pages: ${violations.length === 0 ? 'none' : ''}`);
  for (const line of summariseCSP(violations)) console.log(`  ${line}`);
  for (const line of consoleCSP) console.log(`  console ${line}`);
  expect(violations).toEqual([]);
  expect(consoleCSP).toEqual([]);

  // Positive control: an inline style attribute is refused and reported, so
  // "none" above means none, not a broken listener or an unenforced policy.
  const colour = await page.evaluate(() => {
    const d = document.createElement('div');
    d.id = 'csp-probe';
    d.setAttribute('style', 'color: rgb(1, 2, 3)');
    document.body.appendChild(d);
    return getComputedStyle(d).color;
  });
  expect(colour).not.toBe('rgb(1, 2, 3)');
  await expect.poll(() => violations.map((v) => `${v.disposition} ${v.directive}`)).toContain('enforce style-src-attr');
});
