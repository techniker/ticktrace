// WebSocket time synchronisation against GET /api/v1/time/ws.
//
// Each exchange is NTP-style: the client sends {"i":<seq>} and stamps t1 with
// performance.now() just before sending; the server replies
// {"i":<seq>,"t2":"<ns>","t3":"<ns>"} (Unix ns, UTC, as decimal strings); t4
// is performance.now() read as the first statement of onmessage. Then
//
//   θ   = ((t2 − t1) + (t3 − t4)) / 2      (ms; maps performance.now() to server time)
//   RTT = (t4 − t1) − (t3 − t2)
//
// θ is evaluated as (t2 + t3)/2 − (t1 + t4)/2 with t2 + t3 summed in BigInt
// first, so the large server stamps are rounded to a double only once.
//
// and the displayed time is performance.now() + θ. performance.timeOrigin is
// deliberately not used; Date.now() only serves to detect discontinuities.
//
// Asymmetry: with outbound delay a and return delay b, t2 = t1 + a + θ and
// t4 = t3 − θ + b, so θ̂ = θ + (a − b)/2. The bias is bounded by RTT/2 (a, b ≥ 0),
// which is why RTT/2 is the uncertainty of a single exchange.
//
// Clamp floor: t1 and t4 are clamped readings, each off by e1, e4 ∈ [0, q)
// where q is the floor. Then θ̂_m = θ̂ + (e1 + e4)/2 and
// RTT_m = RTT + e1 − e4, so the worst-case error is RTT_m/2 + q, not
// max(RTT_m/2, q); minimum-RTT selection even favours samples whose RTT is
// understated by quantisation. Hence u_sel = RTT_m/2 + floor.

/** Exchanges per startup or resync burst, and their spacing. */
export const BURST_SIZE = 8;
export const BURST_SPACING_MS = 250;
/** Exchanges per periodic burst, and the interval between bursts. */
export const PERIODIC_SIZE = 4;
export const PERIODIC_INTERVAL_MS = 60_000;
/** A reply arriving later than this after its request is ignored. */
export const EXCHANGE_TIMEOUT_MS = 2_000;
/** Retry delay after a burst got no valid reply while the clock is not synced. */
export const RETRY_MS = 5_000;
/** Without a successful burst for this long the state becomes `stale`. */
export const STALE_AFTER_MS = 120_000;
/**
 * Holdover growth of the uncertainty: 100 ppm, a typical oscillator
 * tolerance (an assumed bound on how fast the browser's monotonic clock may
 * drift from the server's, not a measured property of this machine). It is
 * applied continuously from the selected exchange, since drift accrues from
 * the measurement onward.
 */
export const HOLDOVER_RATE = 100e-6;
/**
 * Date.now() vs performance.now() disagreement that counts as a jump; the
 * effective threshold is max(this, 2 × clamp floor) so that coarse clocks do
 * not trigger on quantisation alone.
 */
export const DISCONTINUITY_MS = 5;
const CHECK_INTERVAL_MS = 1_000;
const BACKOFF_BASE_MS = 1_000;
const BACKOFF_MAX_MS = 30_000;
const WS_OPEN = 1;

export type SyncState = 'syncing' | 'synced' | 'stale' | 'resync';

/**
 * A snapshot published to subscribers whenever the state or the selected
 * exchange changes. For display use the handle's nowMs() and uncertaintyMs(),
 * which apply the gates and the holdover growth live.
 *
 * - offsetMs: θ of the selected exchange in `synced` and `stale`; NaN in
 *   `syncing` and `resync`, so no ungated time can be derived from it.
 * - uncertaintyAtSyncMs: the static u_sel = RTT/2 + clamp floor at
 *   lastSyncPerf (Infinity in `syncing` and `resync`). It does not include
 *   the holdover growth since then; see uncertaintyAt().
 * - lastSyncPerf: performance.now() (t4) of the selected exchange; NaN before
 *   the first success.
 */
export interface Sync {
  offsetMs: number;
  uncertaintyAtSyncMs: number;
  state: SyncState;
  lastSyncPerf: number;
}

/** The subset of the browser WebSocket used here, so tests can use a fake. */
export interface WebSocketLike {
  readonly readyState: number;
  onopen: ((ev?: unknown) => void) | null;
  onmessage: ((ev: { data: unknown }) => void) | null;
  onclose: ((ev?: unknown) => void) | null;
  onerror: ((ev?: unknown) => void) | null;
  send(data: string): void;
  close(code?: number, reason?: string): void;
}

export type WebSocketFactory = (url: string) => WebSocketLike;

export interface TimerApi {
  setTimeout(fn: () => void, ms: number): unknown;
  clearTimeout(handle: unknown): void;
}

interface EventSourceLike {
  addEventListener(type: string, fn: (ev: Event) => void): void;
  removeEventListener(type: string, fn: (ev: Event) => void): void;
}

export interface TimeSyncOptions {
  url: string;
  /** Monotonic clock; defaults to performance.now. */
  now?: () => number;
  /** Wall clock, used only to detect discontinuities; defaults to Date.now. */
  wallNow?: () => number;
  ws?: WebSocketFactory;
  timers?: TimerApi;
  /** Skips feature detection (tests); otherwise measured from now(). */
  clampFloorMs?: number;
  /** Jitter source in [0, 1); defaults to Math.random. */
  random?: () => number;
  /** Wake-event sources; default to the globals when present. null disables. */
  document?: (EventSourceLike & { visibilityState?: string }) | null;
  window?: EventSourceLike | null;
}

export interface Reading {
  state: SyncState;
  nowMs: number;
  uncertaintyMs: number;
}

export interface TimeSync {
  /** Calls fn now with the current snapshot and on every change. */
  subscribe(fn: (s: Sync) => void): () => void;
  /**
   * Server time in Unix ms at performance.now(), i.e. now() + θ, in the
   * `synced` and `stale` states. NaN in `syncing` (no measurement yet) and in
   * `resync` (after a jump or wake the old mapping is not trusted); gate on
   * the state rather than showing an uncorrected value. The Date.now() vs
   * performance.now() discontinuity check also runs inline here, so the first
   * call after a wake already returns NaN (and starts the resync) instead of
   * a time behind by the sleep length.
   */
  nowMs(): number;
  /** The live uncertainty bound in ms; Infinity whenever nowMs() is NaN. */
  uncertaintyMs(): number;
  /**
   * The renderer API: one performance.now() reading and one discontinuity
   * check yield a consistent triple, so a finite time is never paired with an
   * Infinity bound (or the reverse), as two separate getter calls could do
   * when a jump is first seen by the second one. In `syncing` and `resync`
   * nowMs is NaN and uncertaintyMs Infinity. May start a resync (and notify
   * subscribers) synchronously; the returned state reflects that.
   */
  read(): Reading;
  stop(): void;
}

/**
 * Converts a decimal nanosecond string to milliseconds without losing digits:
 * the whole milliseconds and the sub-ms remainder are split in BigInt before
 * either becomes a Number. Number(ns)/1e6 would first round ns to a double
 * (ulp 256 ns near today) and then round again.
 */
export function nsToMs(ns: string | bigint): number {
  const b = typeof ns === 'bigint' ? ns : BigInt(ns);
  return Number(b / 1_000_000n) + Number(b % 1_000_000n) / 1e6;
}

/**
 * Smallest nonzero step of the clock observed over a short busy loop,
 * bounded by budgetMs of clock time and by maxIter calls (so a clock that
 * never moves cannot hang it). Infinity when no step was seen.
 */
export function measureClockStep(now: () => number, budgetMs = 3, maxIter = 200_000): number {
  const start = now();
  let prev = start;
  let step = Infinity;
  for (let n = 0; n < maxIter; n++) {
    const t = now();
    if (t === prev) continue;
    if (t > prev && t - prev < step) step = t - prev;
    prev = t;
    if (t - start >= budgetMs) break;
  }
  return step;
}

/**
 * The resolution floor for displayed uncertainty. performance.now() is
 * clamped to 0.1 ms in Chrome and 1 ms in Firefox and Safari: a step of
 * 0.5 ms or more means a coarse clamp and gives 1 ms (or the step itself if
 * coarser still, e.g. under fingerprinting resistance); otherwise the floor
 * is max(step, 0.1 ms). No observed step falls back to 1 ms.
 */
export function clampFloorFromStep(step: number): number {
  if (!Number.isFinite(step) || step <= 0) return 1;
  if (step >= 0.5) return Math.max(1, step);
  return Math.max(step, 0.1);
}

/** Live uncertainty for a snapshot at the given performance.now(). */
export function uncertaintyAt(s: Sync, perfNow: number): number {
  if (s.state === 'syncing' || s.state === 'resync') return Infinity;
  return s.uncertaintyAtSyncMs + HOLDOVER_RATE * Math.max(0, perfNow - s.lastSyncPerf);
}

interface Sample {
  theta: number;
  rtt: number;
  t4: number;
}

interface Pending {
  t1: number;
  timer: unknown;
}

interface Burst {
  toSend: number;
  pending: Map<number, Pending>;
  samples: Sample[];
  sendTimer: unknown;
  /** 8-exchange burst (startup, reconnect, resync): triggers do not restart it. */
  full: boolean;
}

const DECIMAL = /^-?\d{1,20}$/;

export function createTimeSync(opts: TimeSyncOptions): TimeSync {
  const now = opts.now ?? (() => performance.now());
  const wallNow = opts.wallNow ?? (() => Date.now());
  const factory: WebSocketFactory = opts.ws ?? ((url) => new WebSocket(url) as unknown as WebSocketLike);
  const timers: TimerApi = opts.timers ?? {
    setTimeout: (fn, ms) => globalThis.setTimeout(fn, ms),
    clearTimeout: (h) => globalThis.clearTimeout(h as ReturnType<typeof globalThis.setTimeout>),
  };
  const random = opts.random ?? Math.random;
  const doc =
    opts.document !== undefined ? opts.document : typeof document !== 'undefined' ? document : null;
  const win = opts.window !== undefined ? opts.window : typeof window !== 'undefined' ? window : null;
  const floor = opts.clampFloorMs ?? clampFloorFromStep(measureClockStep(now));
  const jumpMs = Math.max(DISCONTINUITY_MS, 2 * floor);

  let state: SyncState = 'syncing';
  let offset = NaN;
  let uSel = Infinity;
  let lastSyncPerf = NaN;

  const subs = new Set<(s: Sync) => void>();
  let ws: WebSocketLike | null = null;
  let stopped = false;
  let seq = 0;
  let lastSend = -Infinity;
  let burst: Burst | null = null;
  let burstTimer: unknown = null;
  let reconnectTimer: unknown = null;
  let checkTimer: unknown = null;
  let attempts = 0;
  let lastWall = wallNow();
  let lastPerf = now();

  const trusted = () => state === 'synced' || state === 'stale';
  const snapshot = (): Sync => ({
    offsetMs: trusted() ? offset : NaN,
    uncertaintyAtSyncMs: trusted() ? uSel : Infinity,
    state,
    lastSyncPerf,
  });
  // Re-entrancy safe: a subscriber may call nowMs()/read(), which can start a
  // resync and emit again. A nested emit only flags the outer loop, which
  // stops delivering its now-outdated snapshot and restarts with the latest,
  // so every subscriber's last snapshot is the current one.
  let emitting = false;
  let emitAgain = false;
  const emit = () => {
    if (emitting) {
      emitAgain = true;
      return;
    }
    emitting = true;
    try {
      do {
        emitAgain = false;
        const s = snapshot();
        for (const fn of [...subs]) {
          if (emitAgain) break;
          if (!subs.has(fn)) continue;
          // A throwing subscriber must not skip the others or abort the
          // caller (e.g. finishBurst, which schedules the next burst after
          // emitting); it is reported instead.
          try {
            fn(s);
          } catch (err) {
            console.error('timesync: subscriber threw', err);
          }
        }
      } while (emitAgain);
    } finally {
      emitting = false;
    }
  };
  const setState = (s: SyncState) => {
    if (s === state) return;
    state = s;
    emit();
  };
  const clear = (h: unknown) => {
    if (h !== null) timers.clearTimeout(h);
  };

  // --- bursts ---------------------------------------------------------------

  function abortBurst() {
    if (!burst) return;
    clear(burst.sendTimer);
    for (const p of burst.pending.values()) clear(p.timer);
    burst = null;
  }

  function startBurst(size: number) {
    abortBurst();
    clear(burstTimer);
    burstTimer = null;
    if (stopped || !ws || ws.readyState !== WS_OPEN) return; // the next open runs one
    const b: Burst = { toSend: size, pending: new Map(), samples: [], sendTimer: null, full: size === BURST_SIZE };
    burst = b;
    // Keep every send at least one spacing after the previous one, even when
    // a trigger restarts a burst, so the server's 20/s limit is never near.
    const wait = Math.min(BURST_SPACING_MS, Math.max(0, lastSend + BURST_SPACING_MS - now()));
    if (wait > 0) b.sendTimer = timers.setTimeout(() => sendNext(b), wait);
    else sendNext(b);
  }

  function sendNext(b: Burst) {
    b.sendTimer = null;
    if (burst !== b) return;
    if (ws && ws.readyState === WS_OPEN) {
      const i = ++seq;
      const msg = JSON.stringify({ i });
      const t1 = now();
      ws.send(msg);
      lastSend = t1;
      const timer = timers.setTimeout(() => {
        b.pending.delete(i);
        maybeFinish(b);
      }, EXCHANGE_TIMEOUT_MS);
      b.pending.set(i, { t1, timer });
    }
    b.toSend--;
    if (b.toSend > 0) b.sendTimer = timers.setTimeout(() => sendNext(b), BURST_SPACING_MS);
    else maybeFinish(b);
  }

  function maybeFinish(b: Burst) {
    if (burst === b && b.toSend === 0 && b.pending.size === 0) finishBurst();
  }

  function finishBurst() {
    const b = burst;
    if (!b) return;
    abortBurst();
    let best: Sample | null = null;
    for (const s of b.samples) if (!best || s.rtt < best.rtt) best = s;
    if (best) {
      offset = best.theta;
      uSel = best.rtt / 2 + floor;
      lastSyncPerf = best.t4;
      state = 'synced';
      emit();
      schedule(PERIODIC_SIZE, PERIODIC_INTERVAL_MS);
    } else {
      schedule(state === 'synced' ? PERIODIC_SIZE : BURST_SIZE, state === 'synced' ? PERIODIC_INTERVAL_MS : RETRY_MS);
    }
  }

  function schedule(size: number, ms: number) {
    clear(burstTimer);
    burstTimer = timers.setTimeout(() => {
      burstTimer = null;
      startBurst(size);
    }, ms);
  }

  function onMessage(ev: { data: unknown }, t4: number) {
    const b = burst;
    if (!b || typeof ev.data !== 'string') return;
    let msg: unknown;
    try {
      msg = JSON.parse(ev.data);
    } catch {
      return;
    }
    if (typeof msg !== 'object' || msg === null) return;
    const { i, t2, t3 } = msg as { i?: unknown; t2?: unknown; t3?: unknown };
    if (typeof i !== 'number' || typeof t2 !== 'string' || typeof t3 !== 'string') return;
    const p = b.pending.get(i);
    if (!p || !DECIMAL.test(t2) || !DECIMAL.test(t3)) return; // late, unknown or malformed
    const t2n = BigInt(t2);
    const t3n = BigInt(t3);
    if (t3n < t2n) return;
    clear(p.timer);
    b.pending.delete(i);
    const theta = nsToMs(t2n + t3n) / 2 - (p.t1 + t4) / 2;
    // A negative RTT can only come from clock quantisation; the floor covers it.
    const rtt = Math.max(0, t4 - p.t1 - nsToMs(t3n - t2n));
    b.samples.push({ theta, rtt, t4 });
    attempts = 0; // the server answers: reset the backoff (not on open alone)
    maybeFinish(b);
  }

  // --- connection -----------------------------------------------------------

  function connect() {
    reconnectTimer = null;
    if (stopped) return;
    let sock: WebSocketLike;
    try {
      sock = factory(opts.url);
    } catch {
      scheduleReconnect();
      return;
    }
    ws = sock;
    sock.onopen = () => {
      if (ws !== sock) return;
      startBurst(BURST_SIZE);
    };
    sock.onmessage = (ev) => {
      const t4 = now();
      if (ws === sock) onMessage(ev, t4);
    };
    sock.onerror = () => {
      if (ws === sock) sock.close(); // close follows and handles the reconnect
    };
    sock.onclose = () => {
      if (ws !== sock) return;
      ws = null;
      // Replies already received stay valid; nothing more can arrive.
      if (burst) {
        clear(burst.sendTimer);
        burst.toSend = 0;
        for (const p of burst.pending.values()) clear(p.timer);
        burst.pending.clear();
        finishBurst();
      }
      scheduleReconnect();
    };
  }

  function scheduleReconnect() {
    if (stopped) return;
    const step = Math.min(BACKOFF_MAX_MS, BACKOFF_BASE_MS * 2 ** attempts);
    attempts++;
    reconnectTimer = timers.setTimeout(connect, step * (0.5 + 0.5 * random()));
  }

  // --- discontinuities, wake and staleness ----------------------------------

  function resync() {
    if (stopped) return;
    if (state === 'synced' || state === 'stale') setState('resync');
    if (burst?.full) {
      // An 8-exchange burst is already running: keep its send schedule (no
      // restart, so triggers cannot stall or crowd it), but drop what was
      // measured before this trigger, since a suspend can shift the
      // perf-to-server mapping and must not mix into the selection.
      for (const p of burst.pending.values()) clear(p.timer);
      burst.pending.clear();
      burst.samples = [];
      maybeFinish(burst);
      return;
    }
    startBurst(BURST_SIZE);
  }

  /** Compares Δwall with Δperf since the last look; on a jump starts a resync. */
  function jumped(p = now()): boolean {
    const w = wallNow();
    const jump = Math.abs(w - lastWall - (p - lastPerf)) > jumpMs;
    lastWall = w;
    lastPerf = p;
    if (jump) resync();
    return jump;
  }

  function check() {
    checkTimer = null;
    if (stopped) return;
    if (!jumped() && state === 'synced' && now() - lastSyncPerf > STALE_AFTER_MS) setState('stale');
    checkTimer = timers.setTimeout(check, CHECK_INTERVAL_MS);
  }

  const onVisibility = () => {
    if (doc?.visibilityState === 'visible') resync();
  };
  // A pageshow that is not a back/forward-cache restore is the initial load.
  const onPageShow = (ev: Event) => {
    if ((ev as Event & { persisted?: boolean }).persisted !== false) resync();
  };
  const onResume = () => resync();

  doc?.addEventListener('visibilitychange', onVisibility);
  doc?.addEventListener('resume', onResume);
  win?.addEventListener('pageshow', onPageShow);

  checkTimer = timers.setTimeout(check, CHECK_INTERVAL_MS);
  connect();

  function read(): Reading {
    const p = now();
    if (!trusted() || jumped(p)) return { state, nowMs: NaN, uncertaintyMs: Infinity };
    return { state, nowMs: p + offset, uncertaintyMs: uncertaintyAt(snapshot(), p) };
  }

  return {
    subscribe(fn) {
      subs.add(fn);
      fn(snapshot());
      return () => {
        subs.delete(fn);
      };
    },
    read,
    // Closures, not this.read(): safe to call detached (const { nowMs } = ts).
    nowMs: () => read().nowMs,
    uncertaintyMs: () => read().uncertaintyMs,
    stop() {
      if (stopped) return;
      stopped = true;
      abortBurst();
      clear(burstTimer);
      clear(reconnectTimer);
      clear(checkTimer);
      doc?.removeEventListener('visibilitychange', onVisibility);
      doc?.removeEventListener('resume', onResume);
      win?.removeEventListener('pageshow', onPageShow);
      const sock = ws;
      ws = null;
      if (sock) {
        sock.onopen = sock.onmessage = sock.onclose = sock.onerror = null;
        sock.close(1000, 'stopped');
      }
      subs.clear();
    },
  };
}
