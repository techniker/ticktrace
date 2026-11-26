import { render } from 'svelte/server';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { loadCard, net, refclockMetric, timeoutSignal, type CardData, type ServerInfo } from './api';
import { Cards } from './cards.svelte';
import RefreshNote from './RefreshNote.svelte';

const server: ServerInfo = {
  id: 1,
  label: 'A',
  is_reference: false,
  interval_s: 64,
  state: 'active',
  snmp: true,
};

type Route = Record<string, number | unknown>;

/** fetch answering by path suffix: a number is that HTTP status, anything else 200 JSON. */
function stubFetch(routes: Route) {
  const calls: string[] = [];
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string) => {
      calls.push(url);
      const key = Object.keys(routes).find((k) => url.endsWith(k) || url.includes(`${k}?`));
      const v = key === undefined ? 404 : routes[key];
      if (typeof v === 'number') return new Response('{"error":"x"}', { status: v });
      return new Response(JSON.stringify(v), { status: 200 });
    }),
  );
  vi.spyOn(console, 'error').mockImplementation(() => {});
  return calls;
}

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
  net.timeoutMs = 15_000;
});

/** fetch that never answers on its own and rejects when its signal aborts, like a hung connection. */
function hangingFetch() {
  vi.stubGlobal(
    'fetch',
    vi.fn(
      (_url: string, init?: RequestInit) =>
        new Promise<Response>((_, reject) => {
          init?.signal?.addEventListener('abort', () => reject(init.signal?.reason));
        }),
    ),
  );
  vi.spyOn(console, 'error').mockImplementation(() => {});
}

const sample = { t_ns: '1', offset_ns: 1, delay_ns: 2, uncertainty_ns: 1, root_delay_ns: 0, root_disp_ns: 0, stratum: 1, li: 0, refid: '', refid_meaning: '', unsync: false };
const snmp = { t_ns: '1', age_s: 1, profile: 'lt', untested: false, poll_interval_s: 60, snapshot: { profile: 'lt', device: {}, ntp: {} } };
const prev: CardData = {
  samples: [sample],
  status: null,
  comparison: null,
  snmp,
  reqrate: { average_over_s: 60, rates: [] },
  refclockOffset: null,
  failed: [],
};

describe('loadCard', () => {
  it('a failed request keeps the previous value and is reported', async () => {
    stubFetch({ '/samples': 500, '/status': 500, '/comparison': 500, '/snmp': 500, '/reqrate': 500 });
    const d = await loadCard(server, prev);
    expect(d.samples).toEqual([sample]);
    expect(d.snmp).toEqual(snmp);
    expect(d.reqrate).toEqual(prev.reqrate);
    expect(d.failed).toEqual(['samples', 'status', 'comparison', 'snmp', 'reqrate']);
  });

  it('without earlier data a failed part stays null but is listed as failed', async () => {
    stubFetch({ '/samples': 503, '/status': {}, '/comparison': {}, '/snmp': 404 });
    const d = await loadCard(server, null);
    expect(d.samples).toBeNull();
    expect(d.failed).toEqual(['samples']);
  });

  it('an empty answer is empty, not failed; a 404 on /snmp means no SNMP (also clearing an old snapshot)', async () => {
    stubFetch({ '/samples': [], '/status': {}, '/comparison': {}, '/snmp': 404 });
    const d = await loadCard(server, prev);
    expect(d.samples).toEqual([]);
    expect(d.snmp).toBeNull();
    expect(d.failed).toEqual([]);
  });
});

describe('refclock offset metric', () => {
  const s = (profile: string, ntp: Record<string, unknown> = {}) => ({ profile, snapshot: { profile, device: {}, ntp } });
  it('is named by the profile; MEINBERG-OS by the refclock row of the snapshot', () => {
    expect(refclockMetric(s('ltng'))).toEqual({ key: 'mbgLtNgNtpRefclockOffset', idx: '0' });
    expect(refclockMetric(s('mbgos', { refclock_index: 1 }))).toEqual({ key: 'mbgOsNtpRefclkOffset', idx: '1' });
    expect(refclockMetric(s('mbgos'))).toBeNull();
    expect(refclockMetric(s('lt'))).toBeNull();
    expect(refclockMetric(null)).toBeNull();
  });

  it('a MEINBERG-OS card loads its integer ns series', async () => {
    const mb = { ...snmp, profile: 'mbgos', snapshot: { profile: 'mbgos', device: {}, ntp: { refclock_index: 1 } } };
    const calls = stubFetch({
      '/samples': [],
      '/status': {},
      '/comparison': {},
      '/snmp': mb,
      '/reqrate': { average_over_s: null, rates: [] },
      '/snmp/metrics': { points: [{ t_ns: '5', int: -3000, uint: null, text: null }] },
    });
    const d = await loadCard(server, null);
    expect(calls).toContain('/api/v1/servers/1/snmp/metrics?key=mbgOsNtpRefclkOffset&idx=1');
    expect(d.refclockOffset).toEqual([{ t_ns: '5', ns: -3000 }]);
    expect(d.failed).toEqual([]);
  });
});

describe('Cards refresh', () => {
  it('a failed server list sets the error and keeps the data shown', async () => {
    stubFetch({ '/api/v1/servers': [server], '/samples': [sample], '/status': {}, '/comparison': {}, '/snmp': 404 });
    const c = new Cards();
    await c.refresh();
    expect(c.error).toBeNull();
    expect(c.okAt).not.toBeNull();
    const okAt = c.okAt;
    stubFetch({ '/api/v1/servers': 500 });
    await c.refresh();
    expect(c.error).toBe('Data could not be refreshed');
    expect(c.servers).toEqual([server]);
    expect(c.data[1].samples).toEqual([sample]);
    expect(c.okAt).toBe(okAt);
  });

  it('a tick while a refresh runs is skipped', async () => {
    const calls = stubFetch({ '/api/v1/servers': [], '/samples': [] });
    const c = new Cards();
    await Promise.all([c.refresh(), c.refresh()]);
    expect(calls.filter((u) => u === '/api/v1/servers')).toHaveLength(1);
  });
});

describe('request timeout', () => {
  it('a hung server list times out, counts as a failed refresh and frees the guard', async () => {
    net.timeoutMs = 20;
    hangingFetch();
    const c = new Cards();
    await c.refresh();
    expect(c.error).toBe('Data could not be refreshed');
    // The guard is free again: the next tick runs (and fails the same way).
    const before = (fetch as unknown as { mock: { calls: unknown[] } }).mock.calls.length;
    await c.refresh();
    expect((fetch as unknown as { mock: { calls: unknown[] } }).mock.calls.length).toBe(before + 1);
  });

  it('a hung card request times out and keeps the previous value', async () => {
    net.timeoutMs = 20;
    hangingFetch();
    const d = await loadCard({ ...server, snmp: false }, prev);
    expect(d.samples).toEqual([sample]);
    expect(d.failed).toEqual(['samples', 'status', 'comparison']);
  });

  it('the fallback without AbortSignal.timeout aborts too', async () => {
    vi.useFakeTimers();
    const orig = AbortSignal.timeout;
    try {
      (AbortSignal as unknown as { timeout?: unknown }).timeout = undefined;
      const s = timeoutSignal(15_000);
      expect(s.aborted).toBe(false);
      vi.advanceTimersByTime(15_000);
      expect(s.aborted).toBe(true);
      expect((s.reason as DOMException).name).toBe('TimeoutError');
    } finally {
      AbortSignal.timeout = orig;
      vi.useRealTimers();
    }
  });
});

describe('RefreshNote', () => {
  it('names the time of the data shown', () => {
    const h = render(RefreshNote, { props: { error: 'Data could not be refreshed', okAt: Date.UTC(2026, 10, 24, 9, 5, 7) } }).body;
    expect(h).toContain('Data could not be refreshed');
    expect(h).toContain('2026-11-24 09:05:07 UTC');
    expect(render(RefreshNote, { props: { error: null, okAt: 1 } }).body).not.toContain('refresh-note');
  });
});
