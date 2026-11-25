import { describe, expect, it, vi } from 'vitest';
import {
  BURST_SPACING_MS,
  HOLDOVER_RATE,
  STALE_AFTER_MS,
  clampFloorFromStep,
  createTimeSync,
  measureClockStep,
  nsToMs,
  type Sync,
  type TimerApi,
  uncertaintyAt,
  type WebSocketLike,
} from './timesync';

// --- deterministic test harness -------------------------------------------

// A discrete-event scheduler: advancing time fires each timer at its due
// time with the perf and wall clocks set to that instant.
class FakeClock implements TimerApi {
  perf = 1000;
  wall = 1_700_000_000_000;
  private seq = 0;
  private timers = new Map<number, { due: number; fn: () => void; order: number }>();

  now = (): number => this.perf;
  wallNow = (): number => this.wall;

  setTimeout = (fn: () => void, ms: number): number => {
    const id = ++this.seq;
    this.timers.set(id, { due: this.perf + Math.max(0, ms), fn, order: id });
    return id;
  };
  clearTimeout = (h: unknown): void => {
    this.timers.delete(h as number);
  };

  advance(ms: number): void {
    const end = this.perf + ms;
    for (;;) {
      let next: [number, { due: number; fn: () => void; order: number }] | undefined;
      for (const e of this.timers) {
        if (e[1].due > end) continue;
        if (!next || e[1].due < next[1].due || (e[1].due === next[1].due && e[1].order < next[1].order)) next = e;
      }
      if (!next) break;
      this.timers.delete(next[0]);
      this.wall += next[1].due - this.perf;
      this.perf = next[1].due;
      next[1].fn();
    }
    this.wall += end - this.perf;
    this.perf = end;
  }
}

class FakeSocket implements WebSocketLike {
  readyState = 0;
  onopen: ((ev?: unknown) => void) | null = null;
  onmessage: ((ev: { data: unknown }) => void) | null = null;
  onclose: ((ev?: unknown) => void) | null = null;
  onerror: ((ev?: unknown) => void) | null = null;
  sent: { i: number; at: number }[] = [];
  closed = false;
  constructor(
    readonly url: string,
    private clock: FakeClock,
    private onSend: (s: FakeSocket, i: number) => void,
  ) {}
  send(data: string): void {
    const i = JSON.parse(data).i as number;
    this.sent.push({ i, at: this.clock.perf });
    this.onSend(this, i);
  }
  close(): void {
    this.closed = true;
    this.readyState = 3;
  }
  open(): void {
    this.readyState = 1;
    this.onopen?.();
  }
  drop(): void {
    this.readyState = 3;
    this.onclose?.();
  }
  deliver(data: string): void {
    this.onmessage?.({ data });
  }
}

// Server-time model: server clock = perf + thetaNs (both exact via integer
// ns). Each exchange k gets outbound delay a, return delay b and server
// processing p, all in ms; null drops the reply.
type Delays = { a: number; b: number; p?: number } | null;

const toNs = (ms: number): bigint => BigInt(Math.round(ms * 1e6));

function harness(opts: {
  thetaNs: bigint;
  delays?: (k: number) => Delays;
  floor?: number;
  autoOpen?: boolean;
  doc?: EventTarget & { visibilityState?: string };
  win?: EventTarget;
  random?: () => number;
}) {
  const clock = new FakeClock();
  const sockets: FakeSocket[] = [];
  let k = 0;
  let delays: (k: number) => Delays = opts.delays ?? (() => ({ a: 10, b: 10 }));
  const sendTimes: number[] = [];
  const onSend = (s: FakeSocket, i: number) => {
    sendTimes.push(clock.perf);
    const d = delays(k++);
    if (!d) return;
    const recv = clock.perf + d.a;
    const t2 = toNs(recv) + opts.thetaNs;
    const t3 = t2 + toNs(d.p ?? 0);
    clock.setTimeout(() => {
      if (s.readyState === 1) s.deliver(JSON.stringify({ i, t2: t2.toString(), t3: t3.toString() }));
    }, d.a + (d.p ?? 0) + d.b);
  };
  const states: Sync[] = [];
  const ts = createTimeSync({
    url: 'ws://test/api/v1/time/ws',
    now: clock.now,
    wallNow: clock.wallNow,
    ws: (url) => {
      const s = new FakeSocket(url, clock, onSend);
      sockets.push(s);
      if (opts.autoOpen !== false) clock.setTimeout(() => s.open(), 0);
      return s;
    },
    timers: clock,
    clampFloorMs: opts.floor ?? FLOOR,
    random: opts.random ?? (() => 1),
    document: opts.doc ?? null,
    window: opts.win ?? null,
  });
  ts.subscribe((s) => states.push({ ...s }));
  return {
    clock,
    sockets,
    states,
    ts,
    sendTimes,
    setDelays(f: (k: number) => Delays) {
      delays = f;
    },
    last: () => states[states.length - 1],
  };
}

const THETA_MS = 5000; // small θ keeps the doubles exact in the exact-assert tests
const THETA_NS = 5_000_000_000n;
const FLOOR = 0.1; // harness default clamp floor
const ulp = (x: number) => 2 ** (Math.floor(Math.log2(Math.abs(x))) - 52);

// --- tests ----------------------------------------------------------------

describe('nsToMs', () => {
  it('converts server nanoseconds to ms exactly where the naive path loses digits', () => {
    const s = '1764533581263700831';
    const naive = Number(BigInt(s)) / 1e6;
    const exact = Number('1764533581263.700831'); // correctly rounded decimal parse
    expect(naive).not.toBe(exact); // the trap is real
    expect(nsToMs(s)).toBe(exact);
  });

  it('handles small and negative values', () => {
    expect(nsToMs('0')).toBe(0);
    expect(nsToMs('1500000')).toBe(1.5);
    expect(nsToMs('-1500000')).toBe(-1.5);
  });
});

describe('clamp floor detection', () => {
  const quantised = (q: number, inc: number) => {
    let c = 0;
    return () => Math.floor((c += inc) / q) * q;
  };

  it('measures the timer step', () => {
    expect(measureClockStep(quantised(1, 0.013))).toBeCloseTo(1, 9);
    expect(measureClockStep(quantised(0.1, 0.0007))).toBeCloseTo(0.1, 9);
  });

  it('gives 1 ms on Safari/Firefox-like 1 ms clamps', () => {
    expect(clampFloorFromStep(measureClockStep(quantised(1, 0.013)))).toBe(1);
    expect(clampFloorFromStep(0.5)).toBe(1);
  });

  it('gives max(step, 0.1 ms) on fine clamps', () => {
    expect(clampFloorFromStep(measureClockStep(quantised(0.1, 0.0007)))).toBeCloseTo(0.1, 9);
    expect(clampFloorFromStep(0.005)).toBe(0.1);
    expect(clampFloorFromStep(0.3)).toBe(0.3);
  });

  it('never claims less than the step on coarser clamps and is conservative when no step is seen', () => {
    expect(clampFloorFromStep(16.7)).toBe(16.7);
    expect(clampFloorFromStep(Infinity)).toBe(1);
  });

  it('is bounded on a clock that never moves', () => {
    expect(measureClockStep(() => 42)).toBe(Infinity);
  });

  it('applies the floor to u when RTT/2 is smaller', () => {
    const h = harness({ thetaNs: THETA_NS, delays: () => ({ a: 0.25, b: 0.25 }), floor: 1 });
    h.clock.advance(5000);
    expect(h.last().state).toBe('synced');
    expect(h.last().uncertaintyAtSyncMs).toBe(0.25 + 1); // RTT/2 + floor
  });
});

describe('before the first burst', () => {
  it('is syncing and nowMs() is NaN, never an uncorrected value', () => {
    const h = harness({ thetaNs: THETA_NS, delays: () => null });
    expect(h.last().state).toBe('syncing');
    expect(h.ts.nowMs()).toBeNaN();
    expect(h.ts.uncertaintyMs()).toBe(Infinity);
    h.clock.advance(10_000);
    expect(h.last().state).toBe('syncing');
    expect(h.ts.nowMs()).toBeNaN();
  });
});

describe('startup burst', () => {
  it('sends 8 exchanges at 250 ms spacing and selects the minimum-RTT one', () => {
    // RTTs: exchange 5 is fastest; its asymmetry gives a recognisable θ.
    const d: Delays[] = [
      { a: 20, b: 20 },
      { a: 15, b: 25 },
      { a: 30, b: 10 },
      { a: 12, b: 12 },
      { a: 50, b: 50 },
      { a: 3, b: 1 }, // RTT 4, θ̂ − θ = (3 − 1)/2 = +1
      { a: 8, b: 8 },
      { a: 40, b: 2 },
    ];
    const h = harness({ thetaNs: THETA_NS, delays: (k) => d[k] ?? null });
    h.clock.advance(4000);
    const s = h.sockets[0];
    expect(s.sent).toHaveLength(8);
    const gaps = s.sent.slice(1).map((e, j) => e.at - s.sent[j].at);
    expect(gaps).toEqual(Array(7).fill(BURST_SPACING_MS));
    expect(h.last().state).toBe('synced');
    expect(h.last().offsetMs).toBe(THETA_MS + 1);
    expect(h.last().uncertaintyAtSyncMs).toBe(2 + FLOOR); // RTT/2 + floor
  });

  it('excludes server processing time from the RTT', () => {
    const h = harness({ thetaNs: THETA_NS, delays: () => ({ a: 5, b: 5, p: 30 }) });
    h.clock.advance(4000);
    expect(h.last().uncertaintyAtSyncMs).toBe(5 + FLOOR);
    expect(h.last().offsetMs).toBe(THETA_MS);
  });
});

describe('offset formula', () => {
  it('has bias (a − b)/2 under asymmetric delays (outbound a, return b)', () => {
    // t2 = t1 + a + θ, t3 = t2, t4 = t3 − θ + b
    // θ̂ = ((t2 − t1) + (t3 − t4))/2 = ((a + θ) + (θ − b))/2 = θ + (a − b)/2
    const a = 12.5;
    const b = 2.5;
    const h = harness({ thetaNs: THETA_NS, delays: () => ({ a, b }) });
    h.clock.advance(4000);
    expect(h.last().offsetMs - THETA_MS).toBe((a - b) / 2);
    expect(h.last().offsetMs - THETA_MS).toBe(5);
    // u = RTT/2 + floor bounds the bias.
    expect(h.last().uncertaintyAtSyncMs).toBe((a + b) / 2 + FLOOR);
  });

  it('is accurate at a realistic Unix epoch offset', () => {
    const thetaNs = 1_764_533_581_263_700_831n;
    const h = harness({ thetaNs, delays: () => ({ a: 4, b: 4 }) });
    h.clock.advance(4000);
    const want = nsToMs(thetaNs);
    expect(Math.abs(h.last().offsetMs - want)).toBeLessThanOrEqual(ulp(want));
    expect(Math.abs(h.ts.nowMs() - (h.clock.perf + want))).toBeLessThanOrEqual(2 * ulp(want));
  });
});

describe('reply validation', () => {
  it('ignores mismatched i, malformed replies and replies after the 2 s timeout', () => {
    const h = harness({ thetaNs: THETA_NS, delays: () => null });
    h.clock.advance(1); // open; first exchange sent
    const s = h.sockets[0];
    const i0 = s.sent[0].i;
    const ok = (i: number, t: number) => JSON.stringify({ i, t2: toNs(t).toString(), t3: toNs(t).toString() });
    s.deliver(ok(i0 + 1000, 1)); // unknown i
    s.deliver('not json');
    s.deliver(JSON.stringify({ i: i0, t2: 1.5, t3: '2' })); // t2 not a decimal string
    s.deliver(JSON.stringify({ i: i0, t2: '9', t3: '8' })); // t3 < t2
    expect(h.last().state).toBe('syncing');
    h.clock.advance(2100); // exchange 0 timed out
    s.deliver(ok(i0, h.clock.perf + THETA_MS));
    h.clock.advance(5000);
    expect(h.last().state).toBe('syncing');
    expect(s.closed).toBe(false);
  });

  it('succeeds with a single valid reply', () => {
    const h = harness({ thetaNs: THETA_NS, delays: (k) => (k === 6 ? { a: 7, b: 7 } : null) });
    h.clock.advance(4500);
    expect(h.last().state).toBe('synced');
    expect(h.last().uncertaintyAtSyncMs).toBe(7 + FLOOR);
  });
});

describe('periodic bursts', () => {
  it('runs 4 exchanges every 60 s, each burst selecting its own minimum', () => {
    const h = harness({ thetaNs: THETA_NS, delays: () => ({ a: 10, b: 10 }) });
    h.clock.advance(4000);
    expect(h.last().uncertaintyAtSyncMs).toBe(10 + FLOOR);
    h.setDelays(() => ({ a: 30, b: 30 })); // later burst is worse; it still wins on its own
    h.clock.advance(60_000);
    expect(h.sockets[0].sent).toHaveLength(12);
    expect(h.last().uncertaintyAtSyncMs).toBe(30 + FLOOR);
    h.clock.advance(60_000);
    expect(h.sockets[0].sent).toHaveLength(16);
  });
});

describe('discontinuity detection', () => {
  it('a Date.now() vs performance.now() jump over 5 ms triggers a resync burst', () => {
    const h = harness({ thetaNs: THETA_NS });
    h.clock.advance(4000);
    expect(h.last().state).toBe('synced');
    const before = h.sockets[0].sent.length;
    h.clock.wall += 6; // wall clock stepped relative to perf
    h.clock.advance(1000);
    expect(h.states.some((s) => s.state === 'resync')).toBe(true);
    expect(h.ts.nowMs()).toBeNaN(); // no precise time until the burst completes
    h.clock.advance(4000);
    expect(h.sockets[0].sent.length - before).toBe(8);
    expect(h.last().state).toBe('synced');
    expect(h.ts.nowMs()).not.toBeNaN();
  });

  it('a 4 ms difference does not', () => {
    const h = harness({ thetaNs: THETA_NS });
    h.clock.advance(4000);
    h.clock.wall += 4;
    h.clock.advance(1500);
    expect(h.states.some((s) => s.state === 'resync')).toBe(false);
  });
});

describe('wake triggers', () => {
  it('visibilitychange to visible, pageshow and resume run a resync burst; stop() detaches', () => {
    const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' });
    const win = new EventTarget();
    const h = harness({ thetaNs: THETA_NS, doc, win });
    h.clock.advance(4000);
    const sent = () => h.sockets[0].sent.length;

    let n = sent();
    doc.visibilityState = 'hidden';
    doc.dispatchEvent(new Event('visibilitychange'));
    h.clock.advance(100);
    expect(sent()).toBe(n); // hidden does nothing

    for (const [target, type] of [
      [doc, 'visibilitychange'],
      [win, 'pageshow'],
      [doc, 'resume'],
    ] as const) {
      doc.visibilityState = 'visible';
      n = sent();
      target.dispatchEvent(new Event(type));
      expect(h.last().state).toBe('resync');
      h.clock.advance(4000);
      expect(sent() - n).toBe(8);
      expect(h.last().state).toBe('synced');
    }

    const docRemove = vi.spyOn(doc, 'removeEventListener');
    const winRemove = vi.spyOn(win, 'removeEventListener');
    h.ts.stop();
    expect(docRemove.mock.calls.map((c) => c[0]).sort()).toEqual(['resume', 'visibilitychange']);
    expect(winRemove.mock.calls.map((c) => c[0])).toEqual(['pageshow']);
    n = sent();
    doc.dispatchEvent(new Event('visibilitychange'));
    win.dispatchEvent(new Event('pageshow'));
    h.clock.advance(120_000);
    expect(sent()).toBe(n);
    expect(h.sockets[0].closed).toBe(true);
  });

  it('never exceeds 20 messages per second, even under a storm of triggers', () => {
    const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' });
    const h = harness({ thetaNs: THETA_NS, doc });
    for (let j = 0; j < 200; j++) {
      doc.dispatchEvent(new Event('visibilitychange'));
      h.clock.advance(17);
    }
    h.clock.advance(10_000);
    const t = h.sendTimes;
    for (let j = 0; j < t.length; j++) {
      expect(t.filter((x) => x >= t[j] && x < t[j] + 1000).length).toBeLessThanOrEqual(20);
    }
  });
});

describe('holdover and staleness', () => {
  it('u grows by 100 ppm from the selected exchange and the state turns stale after 2 min', () => {
    const h = harness({ thetaNs: THETA_NS });
    h.clock.advance(4000);
    const s = h.last();
    expect(s.state).toBe('synced');
    h.setDelays(() => null); // server stops answering; socket stays open

    h.clock.advance(30_000);
    const el = h.clock.perf - s.lastSyncPerf;
    expect(h.ts.uncertaintyMs()).toBeCloseTo(10 + FLOOR + HOLDOVER_RATE * el, 9);
    expect(h.last().state).toBe('synced');

    h.clock.advance(STALE_AFTER_MS - 30_000 + 1000);
    expect(h.last().state).toBe('stale');
    const el2 = h.clock.perf - s.lastSyncPerf;
    expect(h.ts.uncertaintyMs()).toBeCloseTo(10 + FLOOR + 1e-4 * el2, 9);
    expect(h.ts.uncertaintyMs()).toBeGreaterThan(10 + 12); // ≥ 2 min × 100 ppm
    // The clock keeps running from the last θ.
    expect(h.ts.nowMs()).toBe(h.clock.perf + s.offsetMs);

    h.setDelays(() => ({ a: 10, b: 10 }));
    h.clock.advance(15_000); // stale retries every 5 s
    expect(h.last().state).toBe('synced');
    expect(h.last().lastSyncPerf).toBeGreaterThan(s.lastSyncPerf);
    expect(h.ts.uncertaintyMs()).toBeCloseTo(10 + FLOOR + 1e-4 * (h.clock.perf - h.last().lastSyncPerf), 9);
    expect(h.ts.uncertaintyMs()).toBeLessThan(12);
  });
});

describe('websocket down', () => {
  it('keeps the clock running, reconnects with capped exponential backoff and bursts after reconnect', () => {
    const h = harness({ thetaNs: THETA_NS, autoOpen: false });
    h.clock.advance(1);
    h.sockets[0].open();
    h.clock.advance(4000);
    const synced = h.last();
    expect(synced.state).toBe('synced');

    h.sockets[0].drop();
    // random() = 1 gives the top of the jitter range: 1, 2, 4, 8, 16, 30, 30, 30 s.
    const expected = [1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000];
    for (let j = 0; j < expected.length; j++) {
      const n = h.sockets.length;
      h.clock.advance(expected[j] - 1);
      expect(h.sockets.length).toBe(n);
      h.clock.advance(1);
      expect(h.sockets.length).toBe(n + 1);
      h.sockets[n].drop(); // connection attempt fails
    }
    expect(h.last().state).toBe('stale'); // > 2 min disconnected
    expect(h.ts.nowMs()).toBe(h.clock.perf + synced.offsetMs);
    expect(h.ts.uncertaintyMs()).toBeCloseTo(10 + FLOOR + 1e-4 * (h.clock.perf - synced.lastSyncPerf), 9);

    h.clock.advance(30_000);
    const s = h.sockets[h.sockets.length - 1];
    s.open();
    h.clock.advance(4000);
    expect(s.sent).toHaveLength(8);
    expect(h.last().state).toBe('synced');

    // Backoff resets after the first valid reply on the new connection.
    const n = h.sockets.length;
    s.drop();
    h.clock.advance(1000);
    expect(h.sockets.length).toBe(n + 1);
  });

  it('jitter scales the step down to half at random() = 0', () => {
    const h = harness({ thetaNs: THETA_NS, autoOpen: false, random: () => 0 });
    h.clock.advance(1);
    h.sockets[0].drop();
    h.clock.advance(499);
    expect(h.sockets).toHaveLength(1);
    h.clock.advance(1);
    expect(h.sockets).toHaveLength(2);
  });
});

describe('wake, resync and reconnect edge cases', () => {
  it('the first nowMs() after a wake is NaN and starts the resync, before any timer runs', () => {
    const h = harness({ thetaNs: THETA_NS });
    h.clock.advance(4000);
    expect(h.ts.nowMs()).toBe(h.clock.perf + THETA_MS);
    h.clock.wall += 30_000; // suspended 30 s; performance.now() paused
    expect(h.ts.nowMs()).toBeNaN();
    expect(h.last().state).toBe('resync');
    expect(h.ts.uncertaintyMs()).toBe(Infinity);
    h.clock.advance(4000);
    expect(h.last().state).toBe('synced');
    expect(h.ts.nowMs()).toBe(h.clock.perf + THETA_MS);
  });

  it('uncertaintyMs() runs the same inline gate', () => {
    const h = harness({ thetaNs: THETA_NS });
    h.clock.advance(4000);
    h.clock.wall -= 10;
    expect(h.ts.uncertaintyMs()).toBe(Infinity);
    expect(h.last().state).toBe('resync');
  });

  it('snapshots carry no usable offset or bound while syncing or resyncing', () => {
    const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' });
    const h = harness({ thetaNs: THETA_NS, doc });
    expect(h.last().offsetMs).toBeNaN();
    expect(h.last().uncertaintyAtSyncMs).toBe(Infinity);
    h.clock.advance(4000);
    expect(h.last().offsetMs).toBe(THETA_MS);
    doc.dispatchEvent(new Event('visibilitychange'));
    expect(h.last().state).toBe('resync');
    expect(h.last().offsetMs).toBeNaN();
    expect(h.last().uncertaintyAtSyncMs).toBe(Infinity);
  });

  it('the discontinuity threshold is max(5 ms, 2 × floor)', () => {
    const h = harness({ thetaNs: THETA_NS, floor: 16.7 });
    h.clock.advance(4000);
    h.clock.wall += 20; // < 33.4 ms
    h.clock.advance(1500);
    expect(h.states.some((s) => s.state === 'resync')).toBe(false);
    h.clock.wall += 40;
    h.clock.advance(1000);
    expect(h.states.some((s) => s.state === 'resync')).toBe(true);
  });

  it('a trigger during a running resync burst does not restart it but drops earlier samples', () => {
    const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' });
    // Exchanges 8 and 9 (first two of the resync burst) are fast and biased.
    const h = harness({
      thetaNs: THETA_NS,
      doc,
      delays: (k) => (k === 8 || k === 9 ? { a: 3, b: 1 } : { a: 10, b: 10 }),
    });
    h.clock.advance(4000);
    const n = h.sockets[0].sent.length;
    doc.dispatchEvent(new Event('visibilitychange'));
    h.clock.advance(300); // exchanges 8 and 9 answered
    doc.dispatchEvent(new Event('visibilitychange'));
    h.clock.advance(4000);
    expect(h.sockets[0].sent.length - n).toBe(8); // not restarted
    expect(h.last().state).toBe('synced');
    expect(h.last().offsetMs).toBe(THETA_MS); // the biased pre-trigger samples were dropped
    expect(h.last().uncertaintyAtSyncMs).toBe(10 + FLOOR);
  });

  it('resets the backoff on the first valid reply, not on open', () => {
    const h = harness({ thetaNs: THETA_NS, delays: () => null }); // accepts, never answers
    h.clock.advance(1);
    h.sockets[0].drop();
    for (const step of [1000, 2000, 4000]) {
      const n = h.sockets.length;
      h.clock.advance(step - 1);
      expect(h.sockets.length).toBe(n);
      h.clock.advance(1); // reconnect and open
      expect(h.sockets.length).toBe(n + 1);
      h.sockets[n].drop();
    }
  });

  it('ignores a late reply from a periodic burst aborted by a resync', () => {
    const doc = Object.assign(new EventTarget(), { visibilityState: 'visible' });
    const h = harness({ thetaNs: THETA_NS, doc });
    h.clock.advance(4000);
    h.setDelays(() => ({ a: 300, b: 300 }));
    while (h.sockets[0].sent.length === 8) h.clock.advance(10); // first periodic send
    h.setDelays(() => null); // the resync burst gets no answers
    doc.dispatchEvent(new Event('visibilitychange'));
    h.clock.advance(1000); // the periodic reply arrives now
    h.clock.advance(5000);
    expect(h.last().state).toBe('resync');
    expect(h.ts.nowMs()).toBeNaN();
  });

  it('counts the replies received before the socket closed mid-burst', () => {
    const h = harness({ thetaNs: THETA_NS, delays: (k) => (k < 3 ? { a: 5, b: 5 } : null) });
    h.clock.advance(800); // exchanges 0-2 answered, 3 in flight (dropped)
    expect(h.last().state).toBe('syncing');
    h.sockets[0].drop();
    expect(h.last().state).toBe('synced');
    expect(h.last().offsetMs).toBe(THETA_MS);
    expect(h.last().uncertaintyAtSyncMs).toBe(5 + FLOOR);
  });
});

describe('consistency of emitted and read snapshots', () => {
  it('a subscriber starting a resync mid-emit leaves every subscriber on the latest snapshot', () => {
    // Only exchange 7 (sent at 2750) answers, at 4750: after the others timed
    // out (the last at 4500), so its reply completes the burst; the 1 s checks
    // run at 4000 and 5000.
    const h = harness({ thetaNs: THETA_NS, delays: (k) => (k === 7 ? { a: 1000, b: 1000 } : null) });
    const a: Sync[] = [];
    const b: Sync[] = [];
    h.ts.subscribe((x) => {
      a.push({ ...x });
      if (x.state === 'synced') h.ts.nowMs(); // a renderer reading inside the callback
    });
    h.ts.subscribe((x) => b.push({ ...x }));
    h.clock.advance(3740); // perf 4740
    h.clock.wall += 30_000; // woke from suspend; no timer has seen it yet
    h.clock.advance(20); // the queued reply finishes the burst → 'synced' emit
    expect(a.map((x) => x.state)).toEqual(['syncing', 'synced', 'resync']);
    expect(a[a.length - 1].state).toBe('resync');
    expect(b[b.length - 1].state).toBe('resync');
    expect(b[b.length - 1].offsetMs).toBeNaN();
    expect(b.some((x) => x.state === 'synced')).toBe(false); // the outdated snapshot was not delivered
  });

  it('read() returns a consistent triple and runs the jump check once', () => {
    const h = harness({ thetaNs: THETA_NS });
    expect(h.ts.read()).toEqual({ state: 'syncing', nowMs: NaN, uncertaintyMs: Infinity });
    h.clock.advance(4000);
    const r = h.ts.read();
    expect(r.state).toBe('synced');
    expect(r.nowMs).toBe(h.clock.perf + THETA_MS);
    expect(r.uncertaintyMs).toBeCloseTo(10 + FLOOR + HOLDOVER_RATE * (h.clock.perf - h.last().lastSyncPerf), 9);
    h.clock.wall += 30_000;
    expect(h.ts.read()).toEqual({ state: 'resync', nowMs: NaN, uncertaintyMs: Infinity });
  });
});

describe('detached calls, read bounds and throwing subscribers', () => {
  it('nowMs() and uncertaintyMs() work when called detached from the handle', () => {
    const h = harness({ thetaNs: THETA_NS });
    const { nowMs, uncertaintyMs } = h.ts;
    expect(nowMs()).toBeNaN();
    expect(uncertaintyMs()).toBe(Infinity);
    h.clock.advance(4000);
    expect(nowMs()).toBe(h.clock.perf + THETA_MS);
    expect(uncertaintyMs()).toBe(uncertaintyAt(h.last(), h.clock.perf));
  });

  it('read() reports exactly the bound uncertaintyAt() gives for the current snapshot', () => {
    const h = harness({ thetaNs: THETA_NS });
    h.clock.advance(4000);
    for (const dt of [0, 1234.5, 61_000, STALE_AFTER_MS + 7_000]) {
      h.setDelays(() => null);
      h.clock.advance(dt);
      const r = h.ts.read();
      expect(r.uncertaintyMs).toBe(uncertaintyAt(h.last(), h.clock.perf));
    }
  });

  it('a throwing subscriber is reported and neither skips the others nor stops the sync', () => {
    const errors = vi.spyOn(console, 'error').mockImplementation(() => {});
    try {
      const h = harness({ thetaNs: THETA_NS });
      const boom = new Error('subscriber failed');
      h.ts.subscribe((x) => {
        if (x.state === 'synced') throw boom;
      });
      const seen: string[] = [];
      h.ts.subscribe((x) => seen.push(x.state));
      expect(() => h.clock.advance(4000)).not.toThrow();
      expect(seen).toEqual(['syncing', 'synced']);
      expect(h.last().state).toBe('synced');
      expect(errors).toHaveBeenCalledWith(expect.any(String), boom);
      // The periodic burst after the throwing emit is still scheduled.
      const sent = h.sendTimes.length;
      h.clock.advance(60_000 + 2_000);
      expect(h.sendTimes.length).toBeGreaterThan(sent);
    } finally {
      errors.mockRestore();
    }
  });
});
