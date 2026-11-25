// The minute beep: short beeps at :55–:59 and a long beep at :00
// that starts exactly on the minute, scheduled on the Web Audio timeline.
//
// Three clocks are involved:
//
//   server time   S, from TimeSync.read() (nowMs at performance.now() = p)
//   perf time     P, performance.now()
//   context time  C, AudioContext.currentTime (the audio hardware's clock)
//
// Server → perf: a beep due at server time s must be heard at
//   P_target = p + (s − nowMs)
// with nowMs and p read together. Nothing is scheduled unless the sync state
// is `synced` or `stale`, since nowMs is NaN otherwise.
//
// Perf → context, re-anchored every second (ANCHOR_MS) and whenever the
// context has not been running (its clock stops while suspended):
//
//   - Output timestamp (preferred). getOutputTimestamp() returns
//     {contextTime, performanceTime}, where contextTime is "the time of the
//     sample frame which is currently being rendered by the audio output
//     device" and performanceTime "the moment when the sample frame
//     corresponding to the stored contextTime value was rendered by the audio
//     output device" (W3C Web Audio API, getOutputTimestamp()). The pair maps
//     context time to the moment a sample leaves the device, so the output
//     latency is already included and is not subtracted again:
//       when = contextTime + (P_target − performanceTime) / 1000
//     Unusable, so the fallback applies for that anchor: both members zero
//     (nothing rendered yet), contextTime ahead of currentTime, or a
//     performanceTime more than TS_MAX_AGE_MS old (a timestamp left over from
//     before a suspension) or more than TS_MAX_AHEAD_MS in the future.
//
//   - currentTime + outputLatency (fallback). currentTime and
//     performance.now() are read at one instant; a sample at context time C
//     is heard about outputLatency later, so
//       when = currentTime + (P_target − p_anchor) / 1000 − outputLatency
//     currentTime advances in render quanta, so this pairing carries up to
//     one quantum (a few ms) of error.
//
//   - Neither: the same pairing without a latency term; the UI then states
//     that audio latency is uncompensated (baseLatency alone does not cover
//     the device path, so it is not used).
//
// The scheduler runs every TICK_MS. For each candidate second it computes
// `when` first and applies the lookahead on the context timeline: a beep is
// scheduled once currentTime − LATE_S ≤ when ≤ currentTime + LOOKAHEAD_MS
// (half a second, so a main thread held up for a few hundred ms around a
// second does not lose that second's beep).
// Since `when` precedes the audible time by the output latency, candidates
// are taken up to nowMs + LOOKAHEAD_MS + the latency estimate (capped at
// MAX_LATENCY_S; above it nothing is scheduled and the UI says the latency
// is too high to compensate). Each beep is identified by its server second and is marked
// handled only once scheduled or truly late, so re-anchoring never schedules
// one twice. A beep whose start is already more than LATE_S in the context's
// past is skipped rather than played late.

import type { Reading } from './timesync';

export interface BeepConfig {
  short_hz: number;
  short_ms: number;
  long_hz: number;
  long_ms: number;
}

export type Compensation = 'timestamp' | 'outputLatency' | 'none';

export const TICK_MS = 25;
/**
 * How far ahead of its start a beep is put on the audio timeline. Once
 * there it sounds on time whatever the main thread does, so this is also
 * the longest stall of the page (a long task, a busy machine) that cannot
 * cost a beep. Over half a second the perf-to-context mapping does not
 * drift by anything audible, and the start itself is sample-accurate.
 */
export const LOOKAHEAD_MS = 500;
export const ANCHOR_MS = 1000;
/** A beep whose start time is further in the past than this is skipped. */
export const LATE_S = 0.003;
/** Attack and release of the gain envelope, against clicks. */
export const RAMP_S = 0.004;
/** Peak gain; a sine at full scale is unpleasantly loud. */
export const LEVEL = 0.5;
/** Largest output latency compensated; above it nothing is scheduled (the UI says so). */
export const MAX_LATENCY_S = 1;
/** Output timestamps older than this (by performanceTime) are not used. */
export const TS_MAX_AGE_MS = 250;
/** Tolerance for a performanceTime slightly ahead of performance.now(). */
export const TS_MAX_AHEAD_MS = 20;

/** Bounds of the beep parameters (internal/dashcfg MinHz…MaxMs) and the defaults. */
export const BEEP_BOUNDS = { minHz: 100, maxHz: 10_000, minMs: 10, maxMs: 5_000 } as const;
export const BEEP_DEFAULTS: BeepConfig = { short_hz: 1000, short_ms: 100, long_hz: 1000, long_ms: 500 };

/** Non-finite or ≤ 0 values fall back to the defaults; the rest is clamped to the bounds. */
export function sanitizeBeepConfig(c: Partial<BeepConfig> | null | undefined): BeepConfig {
  const b = BEEP_BOUNDS;
  const pick = (v: unknown, d: number, lo: number, hi: number) =>
    typeof v === 'number' && Number.isFinite(v) && v > 0 ? Math.min(hi, Math.max(lo, v)) : d;
  const d = BEEP_DEFAULTS;
  return {
    short_hz: pick(c?.short_hz, d.short_hz, b.minHz, b.maxHz),
    short_ms: pick(c?.short_ms, d.short_ms, b.minMs, b.maxMs),
    long_hz: pick(c?.long_hz, d.long_hz, b.minHz, b.maxHz),
    long_ms: pick(c?.long_ms, d.long_ms, b.minMs, b.maxMs),
  };
}

interface ParamLike {
  value?: number;
  setValueAtTime(v: number, t: number): unknown;
  linearRampToValueAtTime(v: number, t: number): unknown;
  cancelScheduledValues?(t: number): unknown;
}
interface NodeLike {
  connect(n: unknown): unknown;
  disconnect(): void;
}
export interface OscillatorLike extends NodeLike {
  type: string;
  frequency: { value: number };
  start(when: number): void;
  stop(when?: number): void;
  onended: (() => void) | null;
}
export interface GainLike extends NodeLike {
  gain: ParamLike;
}
/** The subset of AudioContext used here, so tests can use a fake. */
export interface AudioContextLike {
  readonly currentTime: number;
  readonly state?: string;
  readonly destination: unknown;
  outputLatency?: number;
  baseLatency?: number;
  getOutputTimestamp?(): { contextTime?: number; performanceTime?: number };
  createOscillator(): OscillatorLike;
  createGain(): GainLike;
  resume?(): Promise<void>;
  close(): Promise<void>;
  addEventListener?(type: 'statechange', fn: () => void): void;
  removeEventListener?(type: 'statechange', fn: () => void): void;
}

export interface BeeperOptions {
  sync: { read(): Reading };
  /** Read at each scheduling, so a config loaded later applies; sanitised here. */
  config: () => Partial<BeepConfig>;
  /** Must be called inside the user gesture; null when Web Audio is unavailable. */
  createContext: () => AudioContextLike | null;
  perfNow?: () => number;
  timers?: {
    setInterval(fn: () => void, ms: number): unknown;
    clearInterval(h: unknown): void;
    setTimeout?(fn: () => void, ms: number): unknown;
  };
  /** Called when enabled, compensation, suspension or support changes. */
  onChange?: () => void;
}

export interface Beeper {
  /** Call from the click handler: browsers start audio only in a user gesture. */
  enable(): void;
  disable(): void;
  /** Retries a suspended context; call from a click handler too. */
  resume(): void;
  readonly enabled: boolean;
  readonly compensation: Compensation;
  /** Enabled, but the context is not running (nor closed) and no resume is in progress. */
  readonly suspended: boolean;
  /**
   * The measured output latency exceeds MAX_LATENCY_S: nothing is scheduled,
   * since every beep would enter the context's past, and the UI says so.
   */
  readonly latencyTooHigh: boolean;
  readonly unsupported: boolean;
}

export const SUSPENDED_LABEL = 'audio suspended — tap to resume';
export const TOO_HIGH_LABEL = 'audio latency too high to compensate';

export function latencyLabel(c: Compensation): string {
  switch (c) {
    case 'timestamp':
      return 'audio latency compensated (output timestamp)';
    case 'outputLatency':
      return 'audio latency compensated (outputLatency)';
    default:
      return 'audio latency uncompensated';
  }
}

/** The beep due at server second sMs, if any. */
function beepAt(sMs: number, cfg: BeepConfig): { hz: number; ms: number } | null {
  const sec = ((Math.round(sMs / 1000) % 60) + 60) % 60;
  if (sec === 0) return { hz: cfg.long_hz, ms: cfg.long_ms };
  if (sec >= 55) return { hz: cfg.short_hz, ms: cfg.short_ms };
  return null;
}

interface Anchor {
  ctx: number; // context time
  perf: number; // performance.now() at which ctx is heard (timestamp) or rendered (fallback)
  latency: number; // seconds subtracted from `when`
  takenAt: number;
}

interface Voice {
  osc: OscillatorLike;
  gain: GainLike;
  cancelled: boolean;
}

/** The browser's AudioContext, or null where Web Audio is missing. */
export function browserAudioContext(): AudioContextLike | null {
  const w = globalThis as unknown as {
    AudioContext?: new (o?: object) => AudioContextLike;
    webkitAudioContext?: new (o?: object) => AudioContextLike;
  };
  const Ctor = w.AudioContext ?? w.webkitAudioContext;
  if (!Ctor) return null;
  try {
    return new Ctor({ latencyHint: 'interactive' });
  } catch {
    return null;
  }
}

export function createBeeper(o: BeeperOptions): Beeper {
  const perfNow = o.perfNow ?? (() => performance.now());
  const timers = o.timers ?? {
    setInterval: (fn: () => void, ms: number) => globalThis.setInterval(fn, ms),
    clearInterval: (h: unknown) => globalThis.clearInterval(h as ReturnType<typeof globalThis.setInterval>),
  };
  const later = (fn: () => void, ms: number) =>
    timers.setTimeout ? timers.setTimeout(fn, ms) : globalThis.setTimeout(fn, ms);
  let ctx: AudioContextLike | null = null;
  let timer: unknown = null;
  let anchor: Anchor | null = null;
  let compensation: Compensation = 'none';
  let unsupported = false;
  let resuming = false;
  let tooHigh = false;
  const handled = new Set<number>();
  const voices = new Set<Voice>();

  const changed = () => o.onChange?.();
  const onState = () => {
    const c = ctx;
    if (!c) return;
    if (c.state === 'closed') {
      // Closed by the browser: nothing can play any more; show the beep as off.
      teardown(c, false);
      return;
    }
    if (c.state !== undefined && c.state !== 'running') {
      // The context clock stopped: the mapping no longer holds, and queued
      // voices would sound late after a resume. They are rescheduled (or
      // skipped as late) from a fresh anchor once running again.
      anchor = null;
      if (silenceAll(c)) handled.clear();
    }
    changed();
  };

  const teardown = (c: AudioContextLike, close: boolean) => {
    ctx = null;
    resuming = false;
    tooHigh = false;
    c.removeEventListener?.('statechange', onState);
    if (timer !== null) timers.clearInterval(timer);
    timer = null;
    silenceAll(c);
    handled.clear();
    anchor = null;
    // Close once the fade-out has played.
    if (close) later(() => void c.close().catch(() => {}), RAMP_S * 1000 + 20);
    changed();
  };

  const freshTimestamp = (c: AudioContextLike, p: number) => {
    const ts = c.getOutputTimestamp?.();
    if (!ts) return null;
    const { contextTime: ct, performanceTime: pt } = ts;
    if (typeof ct !== 'number' || typeof pt !== 'number' || !Number.isFinite(ct) || !Number.isFinite(pt)) return null;
    if (ct <= 0 || pt <= 0) return null; // nothing rendered yet
    if (ct > c.currentTime) return null;
    if (pt < p - TS_MAX_AGE_MS || pt > p + TS_MAX_AHEAD_MS) return null; // stale (e.g. from before a suspension)
    return { ct, pt };
  };

  const reanchor = (c: AudioContextLike) => {
    const p = perfNow();
    const ts = freshTimestamp(c, p);
    let next: Compensation;
    if (ts) {
      anchor = { ctx: ts.ct, perf: ts.pt, latency: 0, takenAt: p };
      next = 'timestamp';
    } else {
      // One instant: currentTime and performance.now() back to back.
      const ctxNow = c.currentTime;
      const p2 = perfNow();
      const ol = c.outputLatency;
      const has = typeof ol === 'number' && Number.isFinite(ol) && ol > 0;
      anchor = { ctx: ctxNow, perf: p2, latency: has ? ol : 0, takenAt: p2 };
      next = has ? 'outputLatency' : 'none';
    }
    if (next !== compensation) {
      compensation = next;
      changed();
    }
  };

  const release = (v: Voice) => {
    if (!voices.delete(v)) return;
    v.osc.onended = null;
    v.osc.disconnect();
    v.gain.disconnect();
  };

  /**
   * Fades every active voice out over RAMP_S and stops it, so cancelling does
   * not click. Returns whether any voice was cancelled.
   */
  const silenceAll = (c: AudioContextLike): boolean => {
    const t = c.currentTime;
    let any = false;
    for (const v of voices) {
      if (v.cancelled) continue;
      v.cancelled = any = true;
      const g = v.gain.gain;
      try {
        g.cancelScheduledValues?.(t);
        g.setValueAtTime(typeof g.value === 'number' ? g.value : 0, t);
        g.linearRampToValueAtTime(0, t + RAMP_S);
        v.osc.stop(t + RAMP_S);
      } catch {
        // already stopped
      }
      later(() => release(v), RAMP_S * 1000 + 50);
    }
    return any;
  };

  const play = (c: AudioContextLike, when: number, hz: number, ms: number) => {
    const dur = ms / 1000;
    const ramp = Math.min(RAMP_S, dur / 2);
    const end = when + dur;
    const osc = c.createOscillator();
    const gain = c.createGain();
    osc.type = 'sine';
    osc.frequency.value = hz;
    gain.gain.setValueAtTime(0, when);
    gain.gain.linearRampToValueAtTime(LEVEL, when + ramp);
    gain.gain.setValueAtTime(LEVEL, end - ramp);
    gain.gain.linearRampToValueAtTime(0, end);
    osc.connect(gain);
    gain.connect(c.destination);
    const v: Voice = { osc, gain, cancelled: false };
    voices.add(v);
    osc.onended = () => release(v);
    osc.start(when);
    osc.stop(end);
  };

  const tick = () => {
    const c = ctx;
    if (!c) return;
    if (c.state !== undefined && c.state !== 'running') {
      anchor = null; // the context clock stopped; the old mapping no longer holds
      return;
    }
    const r = o.sync.read();
    const p = perfNow();
    if ((r.state !== 'synced' && r.state !== 'stale') || !Number.isFinite(r.nowMs)) {
      // The mapping is not trusted: drop what is pending; it is rescheduled
      // from the new mapping once synced again.
      if (silenceAll(c)) handled.clear();
      return;
    }
    if (!anchor || p - anchor.takenAt >= ANCHOR_MS) reanchor(c);
    const a = anchor!;
    const cfg = sanitizeBeepConfig(o.config());
    const now = c.currentTime;
    // Context time heard at p; currentTime runs ahead of it by the output latency.
    const heard = a.ctx + (p - a.perf) / 1000 - a.latency;
    const measured = Math.max(0, now - heard);
    const over = measured > MAX_LATENCY_S;
    if (over !== tooHigh) {
      tooHigh = over;
      changed();
    }
    if (over) return; // every beep would already be late: schedule nothing, say so
    const latency = measured;
    for (const k of handled) if (k < r.nowMs - 5_000) handled.delete(k);
    const first = Math.ceil((r.nowMs - LATE_S * 1000) / 1000) * 1000;
    const last = r.nowMs + LOOKAHEAD_MS + latency * 1000;
    for (let s = first; s <= last; s += 1000) {
      if (handled.has(s)) continue;
      const b = beepAt(s, cfg);
      if (!b) continue;
      const when = a.ctx + (p + (s - r.nowMs) - a.perf) / 1000 - a.latency;
      if (when < now - LATE_S) {
        handled.add(s); // too late: skip, never play late
        continue;
      }
      if (when > now + LOOKAHEAD_MS / 1000) continue; // not yet; a later tick takes it
      handled.add(s);
      play(c, Math.max(when, now), b.hz, b.ms);
    }
  };

  const tryResume = (c: AudioContextLike) => {
    if (!c.resume) return;
    resuming = true;
    changed();
    c.resume()
      .catch(() => {})
      .finally(() => {
        resuming = false;
        changed();
      });
  };

  return {
    enable() {
      if (ctx) return;
      const c = o.createContext();
      if (!c) {
        unsupported = true;
        changed();
        return;
      }
      unsupported = false;
      ctx = c;
      anchor = null;
      handled.clear();
      c.addEventListener?.('statechange', onState);
      tryResume(c);
      timer = timers.setInterval(tick, TICK_MS);
      changed();
      tick();
    },
    disable() {
      if (ctx) teardown(ctx, true);
    },
    resume() {
      if (ctx) tryResume(ctx);
    },
    get enabled() {
      return ctx !== null;
    },
    get compensation() {
      return compensation;
    },
    get suspended() {
      return ctx !== null && !resuming && ctx.state !== undefined && ctx.state !== 'running' && ctx.state !== 'closed';
    },
    get latencyTooHigh() {
      return tooHigh;
    },
    get unsupported() {
      return unsupported;
    },
  };
}
