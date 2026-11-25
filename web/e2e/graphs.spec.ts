import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { expect, test, type Page } from '@playwright/test';

// The /graphs gallery and the hot-linkable PNG endpoint (internal/graphsvc)
// against the seeded definitions: lab-offset and lab-stability are public,
// private-graph is not.

const SHOT_DIR = process.env.SHOT_DIR ?? 'screenshots';

async function naturalWidth(page: Page, testid: string): Promise<number> {
  const img = page.getByTestId(testid);
  await expect(img).toBeVisible();
  await expect.poll(() => img.evaluate((el: HTMLImageElement) => el.complete && el.naturalWidth > 0), { timeout: 20_000 }).toBe(true);
  return img.evaluate((el: HTMLImageElement) => el.naturalWidth);
}

test('the gallery lists public graphs with working snippets, never private ones', async ({ page, baseURL, browser }) => {
  const errors: string[] = [];
  page.on('pageerror', (e) => errors.push(String(e)));
  const res = await page.goto('/graphs');
  expect(res?.status()).toBe(200);
  await expect(page.getByRole('heading', { level: 1, name: 'Graphs' })).toBeVisible();
  await expect(page.getByTestId('graph-lab-offset')).toBeVisible();
  await expect(page.getByTestId('graph-lab-stability')).toBeVisible();
  await expect(page.getByTestId('graph-private-graph')).toHaveCount(0);
  await expect(page.getByText('Private comparison')).toHaveCount(0);

  const origin = new URL(baseURL!).origin;
  const snippet = page.getByTestId('snippet-lab-offset');
  await expect(snippet).toHaveValue(
    `<img src="${origin}/graph/lab-offset.png?range=24h&amp;w=2000&amp;h=1200&amp;theme=dark" width="2000" height="1200" alt="Lab offset">`,
  );
  // Each graph opens at its definition's default range (lab-stability: 1h).
  const stabSnippet = page.getByTestId('snippet-lab-stability');
  await expect(stabSnippet).toHaveValue(
    `<img src="${origin}/graph/lab-stability.png?range=1h&amp;w=2000&amp;h=1200&amp;theme=dark" width="2000" height="1200" alt="Lab TDEV">`,
  );
  await expect(page.getByTestId('preview-lab-stability')).toHaveAttribute('src', /[?]range=1h&/);
  await expect(page.getByRole('group', { name: 'Graph time range' }).getByRole('button', { name: 'default' })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  // The preview is the snippet's own URL: the image loads at the requested width.
  expect(await naturalWidth(page, 'preview-lab-offset')).toBe(2000);
  expect(await naturalWidth(page, 'preview-lab-stability')).toBe(2000);
  await page.screenshot({ path: `${SHOT_DIR}/graphs-dark.png`, fullPage: true });

  // Selectors change the snippet and the preview.
  await page.getByRole('group', { name: 'Image size' }).getByRole('button', { name: '640×320' }).click();
  await page.getByRole('group', { name: 'Image theme' }).getByRole('button', { name: 'light' }).click();
  await page.getByRole('group', { name: 'Graph time range' }).getByRole('button', { name: '7d' }).click();
  await expect(snippet).toHaveValue(
    `<img src="${origin}/graph/lab-offset.png?range=7d&amp;w=640&amp;h=320&amp;theme=light" width="640" height="320" alt="Lab offset">`,
  );
  // A range chosen for all graphs overrides every default; "default" restores them.
  await expect(stabSnippet).toHaveValue(/lab-stability\.png\?range=7d&amp;/);
  expect(await naturalWidth(page, 'preview-lab-offset')).toBe(640);
  await page.screenshot({ path: `${SHOT_DIR}/graphs-light-640.png`, fullPage: true });
  await page.getByRole('group', { name: 'Graph time range' }).getByRole('button', { name: 'default' }).click();
  await expect(stabSnippet).toHaveValue(/lab-stability\.png\?range=1h&amp;/);
  await expect(snippet).toHaveValue(/lab-offset\.png\?range=24h&amp;/);
  await page.getByRole('group', { name: 'Graph time range' }).getByRole('button', { name: '7d' }).click();

  // The pasted snippet works in a page of another origin (hot-linking): a
  // small HTTP server on the runner's loopback serves the embedding page,
  // so the image request is cross-origin and CORP must allow it. (A
  // document fulfilled by request interception counts as public address
  // space, and Chromium then blocks the private-network image regardless
  // of the server's headers.)
  const src = (await snippet.inputValue()).match(/src="([^"]+)"/)![1].replaceAll('&amp;', '&');
  const server = createServer((_req, res) => {
    res.writeHead(200, { 'Content-Type': 'text/html' });
    res.end(`<!doctype html><html><body><img id="x" src="${src}"></body></html>`);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  const embedOrigin = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  expect(embedOrigin).not.toBe(origin);
  // A fresh context: nothing cached from the gallery's own preview.
  const embedder = await browser.newContext();
  try {
    const ext = await embedder.newPage();
    const imgResp = ext.waitForResponse((r) => r.url() === src);
    await ext.goto(`${embedOrigin}/`);
    expect(new URL(ext.url()).origin).toBe(embedOrigin);
    const resp = await imgResp;
    expect(resp.status()).toBe(200);
    expect(resp.headers()['cross-origin-resource-policy']).toBe('cross-origin');
    await expect.poll(() => ext.locator('#x').evaluate((el: HTMLImageElement) => el.naturalWidth), { timeout: 20_000 }).toBe(640);
  } finally {
    await embedder.close();
    server.close();
  }
  expect(errors).toEqual([]);
});

test('the PNG endpoint: headers, 304, HEAD, bounds and identical 404s', async ({ request }) => {
  const r = await request.get('/graph/lab-offset.png?w=640&h=320');
  expect(r.status()).toBe(200);
  const h = r.headers();
  expect(h['content-type']).toBe('image/png');
  expect(h['cache-control']).toBe('public, max-age=60');
  expect(h['x-content-type-options']).toBe('nosniff');
  expect(h['cross-origin-resource-policy']).toBe('cross-origin');
  expect(h['content-disposition']).toBe('inline; filename="lab-offset.png"');
  expect(h['x-frame-options']).toBeUndefined();
  // The image class of the security headers: embeddable anywhere, so no
  // content security policy (no frame-ancestors) in either form.
  expect(h['content-security-policy']).toBeUndefined();
  expect(h['content-security-policy-report-only']).toBeUndefined();
  expect(h['referrer-policy']).toBe('strict-origin-when-cross-origin');
  expect(Number(h['age'])).toBeGreaterThanOrEqual(0);
  expect(h['etag']).toMatch(/^"[0-9a-f]{64}"$/);
  const body = await r.body();
  expect(body.subarray(1, 4).toString()).toBe('PNG');
  expect(body.readUInt32BE(16)).toBe(640); // IHDR width
  expect(body.readUInt32BE(20)).toBe(320);

  const again = await request.get('/graph/lab-offset.png?w=640&h=320', { headers: { 'If-None-Match': h['etag'] } });
  expect(again.status()).toBe(304);

  const head = await request.head('/graph/lab-offset.png?w=640&h=320');
  expect(head.status()).toBe(200);
  expect(head.headers()['etag']).toBe(h['etag']);

  const bad = await request.get('/graph/lab-offset.png?w=2001');
  expect(bad.status()).toBe(400);
  expect(await bad.text()).toContain("'w' out of bounds");

  const priv = await request.get('/graph/private-graph.png');
  const unknown = await request.get('/graph/no-such-graph.png');
  expect(priv.status()).toBe(404);
  expect(unknown.status()).toBe(404);
  expect(await priv.text()).toBe(await unknown.text());

  const list = await request.get('/api/v1/graphs');
  expect(list.status()).toBe(200);
  const defs = (await list.json()) as { slug: string }[];
  expect(defs.map((d) => d.slug)).toEqual(['lab-offset', 'lab-stability']);
  expect(JSON.stringify(defs)).not.toContain('server');
});

// The gallery page and the graph list are public-class routes and carry the
// content security policy (enforced; report-only with
// TICKTRACE_CSP_REPORT_ONLY=1). Either way the page must violate nothing: no inline style
// or script, images from the page's own origin only. A violation is
// reported in both modes, so this run also proves the page works enforced.
test('the gallery works under the content security policy without a violation', async ({ page, request }) => {
  for (const path of ['/graphs', '/api/v1/graphs']) {
    const h = (await request.get(path)).headers();
    const csp = h['content-security-policy-report-only'] ?? h['content-security-policy'];
    expect(csp, path).toContain("img-src 'self'");
    expect(csp, path).toContain("style-src 'self'");
    expect(h['cross-origin-resource-policy'], path).toBeUndefined();
  }
  await page.addInitScript(() => {
    const w = window as unknown as { __csp: string[] };
    w.__csp = [];
    document.addEventListener('securitypolicyviolation', (e) => {
      w.__csp.push(`${e.effectiveDirective} ${e.blockedURI} ${e.disposition} ${e.sourceFile}:${e.lineNumber}`);
    });
  });
  const res = await page.goto('/graphs');
  const enforced = res!.headers()['content-security-policy-report-only'] === undefined;
  console.log(`gallery CSP mode: ${enforced ? 'enforced' : 'report-only'}`);
  expect(await naturalWidth(page, 'preview-lab-offset')).toBe(2000);
  expect(await naturalWidth(page, 'preview-lab-stability')).toBe(2000);
  // Every control of a card, so styles applied on interaction count too.
  await page.getByRole('group', { name: 'Image size' }).getByRole('button', { name: '640×320' }).click();
  await page.getByRole('group', { name: 'Image theme' }).getByRole('button', { name: 'light' }).click();
  await page.getByRole('group', { name: 'Graph time range' }).getByRole('button', { name: '7d' }).click();
  expect(await naturalWidth(page, 'preview-lab-offset')).toBe(640);
  await page.getByTestId('graph-lab-offset').getByRole('button', { name: 'Copy' }).click();
  await expect(page.getByTestId('copy-status-lab-offset')).not.toBeEmpty();
  await page.waitForLoadState('networkidle');
  expect(await page.evaluate(() => (window as unknown as { __csp: string[] }).__csp)).toEqual([]);

  // Positive control: the listener does see a violation.
  await page.evaluate(() => {
    const d = document.createElement('div');
    d.setAttribute('style', 'color: red');
    document.body.appendChild(d);
  });
  await expect
    .poll(() => page.evaluate(() => (window as unknown as { __csp: string[] }).__csp.join('\n')))
    .toContain('style-src-attr');
});

test('copy falls back to selecting the snippet without a clipboard, and says so', async ({ page }) => {
  await page.goto('/graphs');
  // Plain http is not a secure context: navigator.clipboard is absent.
  expect(await page.evaluate(() => typeof navigator.clipboard)).toBe('undefined');
  await page.getByTestId('graph-lab-offset').getByRole('button', { name: 'Copy' }).click();
  await expect(page.getByTestId('copy-status-lab-offset')).toContainText('press Ctrl+C');
  await expect(page.getByTestId('copy-status-lab-offset')).toHaveAttribute('aria-live', 'polite');
  const sel = await page.evaluate(() => {
    const el = document.activeElement as HTMLTextAreaElement;
    return { id: el.id, all: el.selectionStart === 0 && el.selectionEnd === el.value.length && el.value.length > 0 };
  });
  expect(sel).toEqual({ id: 'snippet-lab-offset', all: true });
});

test('copy with a clipboard announces success', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (t: string) => void ((window as unknown as { __copied: string }).__copied = t) },
    });
  });
  await page.goto('/graphs');
  await page.getByTestId('graph-lab-offset').getByRole('button', { name: 'Copy' }).click();
  await expect(page.getByTestId('copy-status-lab-offset')).toHaveText('Snippet copied to the clipboard.');
  expect(await page.evaluate(() => (window as unknown as { __copied: string }).__copied)).toContain('/graph/lab-offset.png?range=24h');
});

test('a preview that fails shows an error with a retry', async ({ page }) => {
  let fail = true;
  await page.route((u) => u.pathname === '/graph/lab-offset.png', (route) =>
    fail ? route.fulfill({ status: 503, headers: { 'Retry-After': '5' }, body: 'busy' }) : route.continue(),
  );
  await page.goto('/graphs');
  await expect(page.getByTestId('preview-error-lab-offset')).toBeVisible();
  await expect(page.getByTestId('preview-box-lab-offset')).toHaveAttribute('data-state', 'error');
  // The other preview is unaffected.
  await expect(page.getByTestId('preview-box-lab-stability')).toHaveAttribute('data-state', 'ok', { timeout: 20_000 });
  fail = false;
  await page.getByTestId('preview-error-lab-offset').getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByTestId('preview-box-lab-offset')).toHaveAttribute('data-state', 'ok', { timeout: 20_000 });
  expect(await naturalWidth(page, 'preview-lab-offset')).toBe(2000);
});

test('the gallery reports a failed list and an empty one', async ({ page }) => {
  await page.route('**/api/v1/graphs', (route) => route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"x"}' }));
  await page.goto('/graphs');
  await expect(page.getByRole('alert')).toHaveText('The graph list could not be loaded.');
  await page.unroute('**/api/v1/graphs');
  await page.route('**/api/v1/graphs', (route) => route.fulfill({ contentType: 'application/json', body: '[]' }));
  await page.reload();
  await expect(page.getByTestId('graphs-empty')).toHaveText('No public graphs are defined.');
});
