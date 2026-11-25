import { expect, test, type Page } from '@playwright/test';
import { existsSync } from 'node:fs';
import { request } from 'node:http';

// WebSocket reconnect against the real app: the app container of this e2e
// project is stopped and started again through the Docker Engine API (the
// socket is mounted by compose.yaml). Meanwhile the clock keeps running on
// its last mapping; after the restart the page reconnects and completes a
// new burst. This file runs in its own Playwright project after all others
// (playwright.config.ts), since it takes the app away.

const SOCK = '/var/run/docker.sock';
const PROJECT = process.env.E2E_PROJECT ?? 'ticktrace-e2e';

function docker(method: string, path: string): Promise<{ status: number; body: string }> {
  return new Promise((resolve, reject) => {
    const req = request({ socketPath: SOCK, method, path }, (res) => {
      let body = '';
      res.on('data', (c) => (body += c));
      res.on('end', () => resolve({ status: res.statusCode ?? 0, body }));
    });
    req.on('error', reject);
    req.end();
  });
}

/** The app container of this compose project, found by its compose labels. */
async function appContainer(): Promise<string> {
  const filters = encodeURIComponent(
    JSON.stringify({ label: [`com.docker.compose.project=${PROJECT}`, 'com.docker.compose.service=ticktrace'] }),
  );
  const res = await docker('GET', `/containers/json?all=1&filters=${filters}`);
  const list = JSON.parse(res.body) as { Id: string }[];
  if (list.length !== 1) throw new Error(`expected one ${PROJECT} app container, found ${list.length}`);
  return list[0].Id;
}

async function readoutMs(page: Page): Promise<number> {
  const t = (await page.getByTestId('readout').textContent())!;
  const m = /^(\d\d):(\d\d):(\d\d)\.(\d{3})$/.exec(t);
  if (!m) throw new Error(`readout ${t}`);
  return ((Number(m[1]) * 60 + Number(m[2])) * 60 + Number(m[3])) * 1000 + Number(m[4]);
}

test.skip(!process.env.E2E_DOCKER, 'needs E2E_DOCKER=1 and the Docker socket (make e2e)');

test('the clock keeps running while the app is down and resynchronises after it returns', async ({ page }) => {
  test.setTimeout(120_000);
  expect(existsSync(SOCK), `${SOCK} is mounted`).toBe(true);
  const id = await appContainer();

  // Every reply the page receives, with the socket it arrived on.
  const replies: { ws: number; at: number }[] = [];
  let sockets = 0;
  page.on('websocket', (ws) => {
    if (!ws.url().endsWith('/api/v1/time/ws')) return;
    const n = ++sockets;
    ws.on('framereceived', () => replies.push({ ws: n, at: Date.now() }));
  });

  await page.goto('/');
  const clock = page.getByTestId('clock');
  await expect(clock).toHaveAttribute('data-state', 'synced', { timeout: 15_000 });
  expect(sockets).toBe(1);

  let stopped = false;
  try {
    const stop = await docker('POST', `/containers/${id}/stop?t=2`);
    expect([204, 304]).toContain(stop.status);
    stopped = true;
    const downAt = Date.now();

    // Down: the mapping is kept, so the state stays synced and the corrected
    // readout keeps advancing in step with real time.
    const a = await readoutMs(page);
    await page.waitForTimeout(3_000);
    const b = await readoutMs(page);
    await expect(clock).toHaveAttribute('data-state', 'synced');
    await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d\.\d{3}$/);
    expect(Math.abs(b - a - 3_000)).toBeLessThan(500);
    expect(replies.filter((r) => r.at > downAt)).toEqual([]);

    const start = await docker('POST', `/containers/${id}/start`);
    expect([204, 304]).toContain(start.status);
    stopped = false;
    const upAt = Date.now();

    // Back: a new socket opens (reconnect backoff ≤ 30 s) and receives a burst.
    await expect
      .poll(() => replies.filter((r) => r.ws > 1 && r.at > upAt).length, { timeout: 60_000, intervals: [500] })
      .toBeGreaterThanOrEqual(4);
    expect(sockets).toBeGreaterThan(1);
    await expect(clock).toHaveAttribute('data-state', 'synced');
    await expect(page.getByTestId('readout')).toHaveText(/^\d\d:\d\d:\d\d\.\d{3}$/);
  } finally {
    if (stopped) await docker('POST', `/containers/${id}/start`);
  }
});
