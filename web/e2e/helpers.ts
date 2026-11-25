import type { BrowserContext, Page } from '@playwright/test';

// Dashboard config served instead of the real one, so a test controls the
// faces and beep parameters.
export const BASE_CONFIG = {
  site_title: 'TickTrace',
  faces_enabled: ['digital', 'analog', 'led'],
  default_face: 'digital',
  analog_mode: 'sweep',
  led_color: 'red',
  beep: { short_hz: 1000, short_ms: 100, long_hz: 1000, long_ms: 500 },
  display_tz: null,
  host_clock: { available: true, synced: true, maxerror_us: 12 },
  links: [],
  texts: [],
};

/** Unix ns (decimal string) of the test runner's clock. */
export function nowNs(): string {
  return (BigInt(Date.now()) * 1_000_000n).toString();
}

/**
 * The page drops a host clock reading older than three epochs, so a mocked
 * host_clock without as_of_ns is stamped with the time of the request.
 */
export function withFreshHostClock(cfg: Record<string, unknown>): Record<string, unknown> {
  const hc = cfg.host_clock as Record<string, unknown> | undefined;
  if (!hc || 'as_of_ns' in hc) return cfg;
  return { ...cfg, host_clock: { ...hc, as_of_ns: nowNs() } };
}

export async function config(page: Page, over: Record<string, unknown> = {}) {
  await page.route('**/api/v1/dashboard', (r) => r.fulfill({ json: withFreshHostClock({ ...BASE_CONFIG, ...over }) }));
}

/**
 * A mocked time server whose clock runs offsetMs ahead of the test runner's
 * Date.now(). delayMs holds each reply back (below the 2 s exchange timeout),
 * so a test can keep a burst in flight long enough to observe it.
 */
export async function mockSync(page: Page, offsetMs: number) {
  const ctl = { delayMs: 0 };
  await page.routeWebSocket(/\/api\/v1\/time\/ws$/, (ws) => {
    ws.onMessage((m) => {
      const { i } = JSON.parse(String(m));
      const reply = () => {
        const ns = (BigInt(Date.now() + offsetMs) * 1_000_000n).toString();
        ws.send(JSON.stringify({ i, t2: ns, t3: ns }));
      };
      if (ctl.delayMs > 0) setTimeout(reply, ctl.delayMs);
      else reply();
    });
  });
  return ctl;
}

/** A Content Security Policy violation a page reported. */
export interface Violation {
  directive: string;
  blocked: string;
  sample: string;
  disposition: string;
  source: string;
  page: string;
}

/**
 * Collects the CSP violations of every page of the context (across
 * navigations and reloads) into the returned list. Call before the first
 * navigation.
 */
export async function watchCSP(context: BrowserContext): Promise<Violation[]> {
  const seen: Violation[] = [];
  await context.exposeBinding('__cspReport', ({ page }, v: Omit<Violation, 'page'>) => {
    seen.push({ ...v, page: page.url() });
  });
  await context.addInitScript(() => {
    document.addEventListener('securitypolicyviolation', (e) => {
      const report = (window as unknown as { __cspReport?: (v: unknown) => void }).__cspReport;
      report?.({
        directive: e.effectiveDirective,
        blocked: e.blockedURI,
        sample: e.sample,
        disposition: e.disposition,
        source: `${e.sourceFile}:${e.lineNumber}`,
      });
    });
  });
  return seen;
}

/** The violations as lines for the test log, grouped and counted. */
export function summariseCSP(vs: Violation[]): string[] {
  const n = new Map<string, number>();
  for (const v of vs) {
    const key = `${v.disposition} ${v.directive} ${v.blocked || '-'} ${v.sample ? JSON.stringify(v.sample.slice(0, 60)) : ''} (${new URL(v.page).pathname} ${v.source})`;
    n.set(key, (n.get(key) ?? 0) + 1);
  }
  return [...n].map(([k, c]) => `${c}x ${k}`);
}
