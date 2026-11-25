import { describe, expect, it } from 'vitest';
import {
  createBeeper,
  latencyLabel,
  LOOKAHEAD_MS,
  RAMP_S,
  sanitizeBeepConfig,
  SUSPENDED_LABEL,
  TICK_MS,
  TOO_HIGH_LABEL,
  type AudioContextLike,
  type BeepConfig,
} from './beep';
import type { Reading, SyncState } from './timesync';

const CFG: BeepConfig = { short_hz: 1000, short_ms: 100, long_hz: 1000, long_ms: 500 };

// Server time runs THETA ms ahead of performance.now().
const MINUTE = Date.UTC(2026, 10, 24, 12, 1, 0); // a whole minute
const THETA = MINUTE - 60_000; // perf 54_000 is server 12:00:54.000

interface Osc {
  type: string;
  frequency: { value: number };
  startAt: number | null;
  stopAt: number | null;
  connected: unknown[];
  disconnected: boolean;
  onended: (() => void) | null;
}
interface Gain {
  events: [string, number, number][];
  disconnected: boolean;
}

/**
 * A fake world: perf is performance.now(). The context renders ahead of the
 * output by RENDER_AHEAD seconds, and the device presents context time c at
 * perf 1000 + pausedMs + c·1000 + latencyMs (the output path's true latency).
 * While suspended the context clock stands still; the time it stood still
 * accumulates in pausedMs. The output timestamp reports the sample at the
 * output 5 ms ago, so its performanceTime is never in the future.
 */
function world(o: {
  timestamp?: 'ok' | 'zero' | 'missing' | 'stale' | 'ahead';
  outputLatency?: number;
  latencyMs?: number;
  state?: SyncState;
  ctxState?: string;
  resume?: 'ok' | 'reject' | 'stay';
} = {}) {
  const w = {
    perf: 54_000 - 800, // server 12:00:53.200
    latencyMs: o.latencyMs ?? 40,
    state: (o.state ?? 'synced') as SyncState,
    timestamp: (o.timestamp ?? 'ok') as 'ok' | 'zero' | 'missing' | 'stale' | 'ahead',
    ctxState: o.ctxState ?? 'running',
    resumeMode: o.resume ?? 'ok',
    pausedMs: 0,
    frozenCtx: 0,
    suspendedAt: 0,
    staleTs: { contextTime: 0, performanceTime: 0 },
    listeners: [] as (() => void)[],
    changes: 0,
    created: 0,
    closed: 0,
    resumed: 0,
    oscs: [] as Osc[],
    gains: [] as Gain[],
    interval: null as null | (() => void),
    intervalMs: 0,
    cleared: 0,
  };
  const RENDER_AHEAD = 0.01;
  const ctxNow = () =>
    w.ctxState === 'running' ? (w.perf - 1000 - w.pausedMs) / 1000 + RENDER_AHEAD : w.frozenCtx;
  const outputTs = () => {
    const q = w.perf - 5;
    return { contextTime: (q - 1000 - w.pausedMs - w.latencyMs) / 1000, performanceTime: q };
  };
  const fire = () => w.listeners.forEach((f) => f());
  const suspend = (state = 'suspended') => {
    w.staleTs = outputTs();
    w.frozenCtx = ctxNow();
    w.suspendedAt = w.perf;
    w.ctxState = state;
    fire();
  };
  const run = () => {
    if (w.ctxState === 'running') return;
    w.pausedMs += w.perf - w.suspendedAt;
    w.ctxState = 'running';
    fire();
  };
  if (w.ctxState !== 'running') {
    w.frozenCtx = (w.perf - 1000) / 1000 + RENDER_AHEAD;
    w.suspendedAt = w.perf;
  }
  const ctx: AudioContextLike = {
    get currentTime() {
      return ctxNow();
    },
    get state() {
      return w.ctxState;
    },
    addEventListener(_t: string, f: () => void) {
      w.listeners.push(f);
    },
    removeEventListener(_t: string, f: () => void) {
      w.listeners = w.listeners.filter((x) => x !== f);
    },
    destination: { dest: true },
    baseLatency: 0.005,
    createOscillator() {
      const osc: Osc & Record<string, unknown> = {
        type: 'sine',
        frequency: { value: 0 },
        startAt: null,
        stopAt: null,
        connected: [],
        disconnected: false,
        onended: null,
        connect(n: unknown) {
          osc.connected.push(n);
          return n;
        },
        disconnect() {
          osc.disconnected = true;
        },
        start(t: number) {
          osc.startAt = t;
        },
        stop(t?: number) {
          osc.stopAt = t ?? 0;
        },
      };
      w.oscs.push(osc);
      return osc as never;
    },
    createGain() {
      const g: Gain & Record<string, unknown> = {
        events: [],
        disconnected: false,
        gain: {
          value: 0,
          setValueAtTime: (v: number, t: number) => g.events.push(['set', v, t]),
          linearRampToValueAtTime: (v: number, t: number) => g.events.push(['ramp', v, t]),
          cancelScheduledValues: (t: number) => g.events.push(['cancel', 0, t]),
        },
        connect(n: unknown) {
          return n;
        },
        disconnect() {
          g.disconnected = true;
        },
      };
      w.gains.push(g);
      return g as never;
    },
    resume() {
      w.resumed++;
      if (w.resumeMode === 'reject') return Promise.reject(new Error('not allowed'));
      if (w.resumeMode === 'ok') run();
      return Promise.resolve();
    },
    close() {
      w.closed++;
      return Promise.resolve();
    },
  };
  if (o.outputLatency !== undefined) (ctx as { outputLatency?: number }).outputLatency = o.outputLatency;
  if (w.timestamp !== 'missing') {
    ctx.getOutputTimestamp = () => {
      if (w.timestamp === 'zero') return { contextTime: 0, performanceTime: 0 };
      if (w.timestamp === 'stale') return w.staleTs;
      if (w.timestamp === 'ahead') return { contextTime: ctxNow() + 0.1, performanceTime: w.perf - 5 };
      return outputTs();
    };
  }
  const sync = {
    read(): Reading {
      const ok = w.state === 'synced' || w.state === 'stale';
      return { state: w.state, nowMs: ok ? w.perf + THETA : NaN, uncertaintyMs: ok ? 1 : Infinity };
    },
  };
  let cfg: Partial<BeepConfig> = CFG;
  const beeper = createBeeper({
    sync,
    config: () => cfg,
    createContext: () => {
      w.created++;
      return ctx;
    },
    perfNow: () => w.perf,
    timers: {
      setInterval(fn: () => void, ms: number) {
        w.interval = fn;
        w.intervalMs = ms;
        return 1;
      },
      clearInterval() {
        w.interval = null;
        w.cleared++;
      },
      setTimeout(fn: () => void) {
        fn();
        return 0;
      },
    },
    onChange: () => w.changes++,
  });
  /** Advances perf in TICK_MS steps up to server time serverMs, running the timer. */
  const runTo = (serverMs: number) => {
    while (w.perf + THETA < serverMs) {
      w.perf = Math.min(w.perf + TICK_MS, serverMs - THETA);
      w.interval?.();
    }
  };
  const setCfg = (c: Partial<BeepConfig>) => (cfg = c);
  return { w, ctx, beeper, runTo, setCfg, suspend, run };
}

/** Context time at which a sound must start to be heard at server time s (true device latency). */
const ideal = (s: number, latencyMs: number, pausedMs = 0) => (s - THETA - latencyMs - 1000 - pausedMs) / 1000;
/** The fallback's `when`: currentTime (10 ms ahead of the output) at the target, minus outputLatency. */
const fallback = (s: number, outputLatency: number, pausedMs = 0) =>
  (s - THETA - 1000 - pausedMs) / 1000 + 0.01 - outputLatency;
const flush = () => new Promise((r) => setTimeout(r, 0));
const sec = (n: number) => MINUTE - 60_000 + n * 1000; // server 12:00:n

/** Cancelled without a click: automation cancelled, a RAMP_S ramp to 0, stop at its end, then disconnected. */
function expectFadedOut(osc: Osc, gain: Gain) {
  const i = gain.events.findIndex((e) => e[0] === 'cancel');
  expect(i).toBeGreaterThan(0);
  const t = gain.events[i][2];
  expect(gain.events[i + 1]).toEqual(['set', 0, t]);
  expect(gain.events[i + 2][0]).toBe('ramp');
  expect(gain.events[i + 2][1]).toBe(0);
  expect(gain.events[i + 2][2]).toBeCloseTo(t + RAMP_S, 9);
  expect(osc.stopAt).toBeCloseTo(t + RAMP_S, 9);
  expect(osc.disconnected).toBe(true);
  expect(gain.disconnected).toBe(true);
}

describe('minute beep', () => {
  it('creates nothing and schedules nothing before the user gesture', () => {
    const { w, runTo } = world();
    runTo(sec(61));
    expect(w.created).toBe(0);
    expect(w.interval).toBeNull();
    expect(w.oscs).toHaveLength(0);
  });

  it('schedules :55–:59 short and :00 long at exactly the minute (output timestamp path)', () => {
    const { w, beeper, runTo } = world({ outputLatency: 0.123 });
    beeper.enable();
    expect(w.created).toBe(1);
    expect(w.resumed).toBe(1);
    expect(w.intervalMs).toBe(TICK_MS);
    expect(beeper.compensation).toBe('timestamp');
    runTo(sec(61.5));
    const starts = w.oscs.map((o) => o.startAt);
    const want = [55, 56, 57, 58, 59, 60].map((n) => ideal(sec(n), 40));
    expect(starts).toHaveLength(6);
    starts.forEach((t, i) => expect(t).toBeCloseTo(want[i], 9));
    // outputLatency is not subtracted again on this path.
    expect(w.oscs.map((o) => o.frequency.value)).toEqual([1000, 1000, 1000, 1000, 1000, 1000]);
    w.oscs.slice(0, 5).forEach((o) => expect(o.stopAt! - o.startAt!).toBeCloseTo(0.1, 9));
    expect(w.oscs[5].stopAt! - w.oscs[5].startAt!).toBeCloseTo(0.5, 9);
  });

  it('applies the lookahead on the context timeline, not earlier', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    // `when` precedes the audible time by 40 ms latency + 10 ms render-ahead,
    // so :55 enters the lookahead at server :55 − (LOOKAHEAD_MS + 50).
    runTo(sec(55) - LOOKAHEAD_MS - 50 - 30);
    expect(w.oscs).toHaveLength(0);
    runTo(sec(55) - LOOKAHEAD_MS - 50 + 30);
    expect(w.oscs).toHaveLength(1);
  });

  for (const latencyMs of [250, 400]) {
    it(`plays all beeps on time with ${latencyMs} ms output latency (output timestamp path)`, () => {
      const { w, beeper, runTo } = world({ latencyMs });
      beeper.enable();
      expect(beeper.compensation).toBe('timestamp');
      runTo(sec(61));
      expect(w.oscs).toHaveLength(6);
      [55, 56, 57, 58, 59, 60].forEach((n, i) => expect(w.oscs[i].startAt).toBeCloseTo(ideal(sec(n), latencyMs), 9));
    });

    it(`plays all beeps on time with outputLatency ${latencyMs / 1000} s (fallback path)`, () => {
      const { w, beeper, runTo } = world({ timestamp: 'missing', outputLatency: latencyMs / 1000, latencyMs });
      beeper.enable();
      expect(beeper.compensation).toBe('outputLatency');
      runTo(sec(61));
      expect(w.oscs).toHaveLength(6);
      [55, 56, 57, 58, 59, 60].forEach((n, i) =>
        expect(w.oscs[i].startAt).toBeCloseTo(fallback(sec(n), latencyMs / 1000), 9),
      );
    });
  }

  it('uses short gain ramps so the beep does not click', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(55));
    const g = w.gains[0].events;
    const t0 = w.oscs[0].startAt!;
    expect(g[0]).toEqual(['set', 0, t0]);
    expect(g[1][0]).toBe('ramp');
    expect(g[1][2] - t0).toBeGreaterThan(0.002);
    expect(g[1][2] - t0).toBeLessThanOrEqual(0.005);
    const last = g[g.length - 1];
    expect(last[0]).toBe('ramp');
    expect(last[1]).toBe(0);
    expect(last[2]).toBeCloseTo(w.oscs[0].stopAt!, 9);
  });

  it('re-anchoring each second follows a changed output timestamp', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(56.5));
    w.latencyMs = 90; // e.g. headphones switched to a Bluetooth sink
    runTo(sec(61));
    const s = w.oscs.map((o) => o.startAt!);
    expect(s[0]).toBeCloseTo(ideal(sec(55), 40), 9);
    expect(s[1]).toBeCloseTo(ideal(sec(56), 40), 9);
    // Re-anchored within a second of the change.
    expect(s[3]).toBeCloseTo(ideal(sec(58), 90), 9);
    expect(s[4]).toBeCloseTo(ideal(sec(59), 90), 9);
    expect(s[5]).toBeCloseTo(ideal(sec(60), 90), 9);
  });

  it('falls back to currentTime and subtracts outputLatency when there is no output timestamp', () => {
    for (const timestamp of ['missing', 'zero'] as const) {
      const { w, beeper, runTo } = world({ timestamp, outputLatency: 0.04 });
      beeper.enable();
      expect(beeper.compensation).toBe('outputLatency');
      runTo(sec(61));
      expect(w.oscs).toHaveLength(6);
      // currentTime at perf p is (p − 1000)/1000 + 0.01, so when = that at the target − 0.04.
      [55, 56, 57, 58, 59, 60].forEach((n, i) =>
        expect(w.oscs[i].startAt).toBeCloseTo(fallback(sec(n), 0.04), 9),
      );
    }
  });

  it('flags latency as uncompensated when neither output timestamp nor outputLatency is available', () => {
    const { w, beeper, runTo } = world({ timestamp: 'missing' }); // baseLatency only
    beeper.enable();
    expect(beeper.compensation).toBe('none');
    expect(latencyLabel(beeper.compensation)).toBe('audio latency uncompensated');
    runTo(sec(56));
    expect(w.oscs[0].startAt).toBeCloseTo((sec(55) - THETA - 1000) / 1000 + 0.01, 9);
  });

  it('labels each compensation path', () => {
    expect(latencyLabel('timestamp')).toBe('audio latency compensated (output timestamp)');
    expect(latencyLabel('outputLatency')).toBe('audio latency compensated (outputLatency)');
    expect(latencyLabel('none')).toBe('audio latency uncompensated');
  });

  it('schedules nothing while syncing or resyncing, and cancels pending beeps on resync', () => {
    const { w, beeper, runTo } = world({ state: 'syncing' });
    beeper.enable();
    runTo(sec(57.5));
    expect(w.oscs).toHaveLength(0);
    w.state = 'synced';
    runTo(sec(58) - 50); // :58 scheduled, still pending
    expect(w.oscs).toHaveLength(1);
    w.state = 'resync';
    runTo(sec(58) - 40);
    expectFadedOut(w.oscs[0], w.gains[0]);
    runTo(sec(61));
    expect(w.oscs).toHaveLength(1);
  });

  it('plays in stale (the bound grows but the mapping is still valid)', () => {
    const { w, beeper, runTo } = world({ state: 'stale' });
    beeper.enable();
    runTo(sec(61));
    expect(w.oscs).toHaveLength(6);
  });

  it('never schedules a beep twice across ticks and re-anchors', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(60 + 60 + 1)); // two minutes
    expect(w.oscs).toHaveLength(12);
    const starts = w.oscs.map((o) => o.startAt!.toFixed(6));
    expect(new Set(starts).size).toBe(12);
  });

  it('skips a beep whose start time has already passed instead of playing it late', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(54));
    // The timer stalls (background tab, GC) and wakes 20 ms before :55 in server
    // time; with 40 ms output latency the sound would have had to start 20 ms ago.
    w.perf = sec(55) - 20 - THETA;
    w.interval?.();
    expect(w.oscs).toHaveLength(0);
    runTo(sec(56));
    expect(w.oscs).toHaveLength(1);
    expect(w.oscs[0].startAt).toBeCloseTo(ideal(sec(56), 40), 9);
  });

  it('a 300 ms stall around the minute does not lose the long beep (nor a short one)', () => {
    // The main thread is held up from 200 ms before :00 until 100 ms after
    // it (a long task, garbage collection, a busy machine). The beep was put
    // on the audio timeline before the stall began, so it sounds on time.
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(60) - 200);
    w.perf = sec(60) + 100 - THETA;
    w.interval?.();
    runTo(sec(61));
    expect(w.oscs).toHaveLength(6);
    const long = w.oscs[5];
    expect(long.frequency.value).toBe(CFG.long_hz);
    expect(long.stopAt! - long.startAt!).toBeCloseTo(CFG.long_ms / 1000, 9);
    expect(long.startAt).toBeCloseTo(ideal(sec(60), 40), 9);

    // The same stall around :57.
    const b = world();
    b.beeper.enable();
    b.runTo(sec(57) - 200);
    b.w.perf = sec(57) + 100 - THETA;
    b.w.interval?.();
    b.runTo(sec(61));
    expect(b.w.oscs).toHaveLength(6);
    expect(b.w.oscs[2].startAt).toBeCloseTo(ideal(sec(57), 40), 9);
  });

  it('uses the configured frequencies and durations', () => {
    const { w, beeper, runTo, setCfg } = world();
    setCfg({ short_hz: 880, short_ms: 50, long_hz: 1760, long_ms: 800 });
    beeper.enable();
    runTo(sec(61));
    expect(w.oscs.map((o) => o.frequency.value)).toEqual([880, 880, 880, 880, 880, 1760]);
    expect(w.oscs[0].stopAt! - w.oscs[0].startAt!).toBeCloseTo(0.05, 9);
    expect(w.oscs[5].stopAt! - w.oscs[5].startAt!).toBeCloseTo(0.8, 9);
  });

  it('cleans up nodes after they end', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(55.5));
    w.oscs[0].onended?.();
    expect(w.oscs[0].disconnected).toBe(true);
    expect(w.gains[0].disconnected).toBe(true);
  });

  it('disable stops pending sources, clears the timer and closes the context', () => {
    const { w, beeper, runTo } = world();
    beeper.enable();
    runTo(sec(55) - 50);
    expect(w.oscs).toHaveLength(1);
    beeper.disable();
    expect(beeper.enabled).toBe(false);
    expectFadedOut(w.oscs[0], w.gains[0]);
    expect(w.cleared).toBe(1);
    expect(w.closed).toBe(1);
    runTo(sec(61));
    expect(w.oscs).toHaveLength(1);
    // Enabling again creates a fresh context (again inside a gesture).
    beeper.enable();
    expect(w.created).toBe(2);
  });

  it('reports unsupported when the context cannot be created', () => {
    const b = createBeeper({
      sync: { read: () => ({ state: 'synced', nowMs: 0, uncertaintyMs: 0 }) },
      config: () => CFG,
      createContext: () => null,
      perfNow: () => 0,
      timers: { setInterval: () => 0, clearInterval: () => {} },
    });
    b.enable();
    expect(b.enabled).toBe(false);
    expect(b.unsupported).toBe(true);
  });
  it('re-anchors after a suspension and ignores a stale output timestamp until a fresh one arrives', () => {
    const { w, beeper, runTo, suspend, run } = world({ outputLatency: 0.04 });
    beeper.enable();
    runTo(sec(54));
    expect(beeper.compensation).toBe('timestamp');
    suspend(); // e.g. the OS took the audio device
    runTo(sec(56.5));
    expect(w.oscs).toHaveLength(0); // the context clock is stopped: nothing scheduled
    w.timestamp = 'stale'; // the browser still reports the pre-suspension timestamp
    run();
    const paused = w.pausedMs;
    expect(paused).toBeCloseTo(2500, 6);
    runTo(sec(57.4)); // :58 enters the lookahead only after this
    expect(beeper.compensation).toBe('outputLatency');
    expect(w.oscs).toHaveLength(1); // :57, not late and not shifted by the pause
    expect(w.oscs[0].startAt).toBeCloseTo(fallback(sec(57), 0.04, paused), 9);
    w.timestamp = 'ok';
    runTo(sec(61));
    expect(beeper.compensation).toBe('timestamp');
    expect(w.oscs).toHaveLength(4);
    expect(w.oscs[2].startAt).toBeCloseTo(ideal(sec(59), 40, paused), 9);
    expect(w.oscs[3].startAt).toBeCloseTo(ideal(sec(60), 40, paused), 9);
  });

  it('rejects an output timestamp whose contextTime is ahead of currentTime', () => {
    const { beeper } = world({ timestamp: 'ahead', outputLatency: 0.04 });
    beeper.enable();
    expect(beeper.compensation).toBe('outputLatency');
  });

  it('reports a context that will not resume, and the next click resumes instead of disabling', async () => {
    const { w, beeper, suspend } = world({ ctxState: 'suspended', resume: 'reject' });
    beeper.enable();
    expect(beeper.enabled).toBe(true);
    expect(beeper.suspended).toBe(false); // resume in progress
    await flush();
    expect(beeper.suspended).toBe(true);
    expect(SUSPENDED_LABEL).toBe('audio suspended — tap to resume');
    expect(w.resumed).toBe(1);
    w.resumeMode = 'ok';
    beeper.resume();
    await flush();
    expect(w.resumed).toBe(2);
    expect(beeper.suspended).toBe(false);
    expect(beeper.enabled).toBe(true);
    // A later interruption is seen through statechange.
    const before = w.changes;
    w.resumeMode = 'stay';
    suspend('interrupted');
    expect(w.changes).toBeGreaterThan(before);
    expect(beeper.suspended).toBe(true);
  });

  it('a resume that resolves while the state stays suspended still shows suspended', async () => {
    const { beeper } = world({ ctxState: 'suspended', resume: 'stay' });
    beeper.enable();
    await flush();
    expect(beeper.suspended).toBe(true);
  });

  it('sanitises the config: defaults for non-finite or non-positive values, clamped to the dashcfg bounds', () => {
    expect(sanitizeBeepConfig({ short_hz: 50, short_ms: 1, long_hz: 20_000, long_ms: 9_999 })).toEqual({
      short_hz: 100, short_ms: 10, long_hz: 10_000, long_ms: 5_000,
    });
    expect(sanitizeBeepConfig({ short_hz: NaN, short_ms: 0, long_hz: -5, long_ms: Infinity })).toEqual(CFG);
    expect(sanitizeBeepConfig(null)).toEqual(CFG);
    expect(sanitizeBeepConfig({ short_hz: 880 })).toEqual({ ...CFG, short_hz: 880 });
  });

  it('schedules with the sanitised config', () => {
    const { w, beeper, runTo, setCfg } = world();
    setCfg({ short_hz: 0, short_ms: 99_999, long_hz: NaN, long_ms: 500 });
    beeper.enable();
    runTo(sec(61));
    expect(w.oscs.map((o) => o.frequency.value)).toEqual([1000, 1000, 1000, 1000, 1000, 1000]);
    expect(w.oscs[0].stopAt! - w.oscs[0].startAt!).toBeCloseTo(5, 9);
  });
  it('plays on time just under the 1 s latency cap, and schedules nothing above it, saying so', () => {
    const ok = world({ latencyMs: 950 }); // measured: 950 ms + 10 ms render-ahead
    ok.beeper.enable();
    ok.runTo(sec(61));
    expect(ok.beeper.latencyTooHigh).toBe(false);
    expect(ok.w.oscs).toHaveLength(6);
    expect(ok.w.oscs[5].startAt).toBeCloseTo(ideal(sec(60), 950), 9);

    const { w, beeper, runTo } = world({ latencyMs: 1200 });
    beeper.enable();
    runTo(sec(58));
    expect(beeper.latencyTooHigh).toBe(true);
    expect(TOO_HIGH_LABEL).toBe('audio latency too high to compensate');
    expect(w.oscs).toHaveLength(0);
    const before = w.changes;
    w.latencyMs = 40; // back to a normal sink
    runTo(sec(61));
    expect(beeper.latencyTooHigh).toBe(false);
    expect(w.changes).toBeGreaterThan(before);
    expect(w.oscs.map((o) => o.startAt!)).toHaveLength(2); // :59 and :00 (a re-anchor within 1 s)
    expect(w.oscs[1].startAt).toBeCloseTo(ideal(sec(60), 40), 9);
  });

  it('flags too-high latency on the fallback path as well', () => {
    const { w, beeper, runTo } = world({ timestamp: 'missing', outputLatency: 1.2, latencyMs: 1200 });
    beeper.enable();
    runTo(sec(61));
    expect(beeper.latencyTooHigh).toBe(true);
    expect(w.oscs).toHaveLength(0);
  });

  it('silences queued voices when the context suspends, so nothing sounds late after resume', () => {
    const { w, beeper, runTo, suspend, run } = world();
    beeper.enable();
    runTo(sec(55) - 100); // :55 is queued
    expect(w.oscs).toHaveLength(1);
    suspend();
    expectFadedOut(w.oscs[0], w.gains[0]);
    runTo(sec(55) + 300);
    run();
    runTo(sec(57.4)); // :58 enters the lookahead only after this
    // :55 is past and skipped; :56 and :57 follow the new mapping.
    expect(w.oscs).toHaveLength(3);
    expect(w.oscs[1].startAt).toBeCloseTo(ideal(sec(56), 40, w.pausedMs), 9);
    expect(w.oscs[2].startAt).toBeCloseTo(ideal(sec(57), 40, w.pausedMs), 9);
  });

  it('a context closed by the browser shows the beep as off', () => {
    const { w, beeper, runTo, suspend } = world();
    beeper.enable();
    runTo(sec(55) - 100);
    suspend('closed');
    expect(beeper.enabled).toBe(false);
    expect(beeper.suspended).toBe(false);
    expect(w.cleared).toBe(1);
    expect(w.oscs[0].disconnected).toBe(true);
    runTo(sec(61));
    expect(w.oscs).toHaveLength(1);
  });
});
