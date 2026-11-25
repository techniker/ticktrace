// Kiosk route helpers: query options, face fallback, the nightly reload and
// the screen wake lock. All side effects are injected so they can be tested.

import type { Face } from './dashboard';
import { utcParts, zoneInfo, zonedTimeToUtc } from './time';

export interface KioskOptions {
  /** raw ?tz; validated by resolveTimeZone */
  tz: string | null;
  /** ?seconds: on by default; 0/off/false/no hides the seconds */
  seconds: boolean;
  /** ?beep: off by default; 1/on/true/yes shows the "tap to enable beep" control (audio needs a gesture) */
  beep: boolean;
  /** ?theme: dark or light; anything else follows the page default */
  theme: 'dark' | 'light' | null;
}

function flag(v: string | null, dflt: boolean): boolean {
  if (v === null) return dflt;
  const s = v.trim().toLowerCase();
  if (['1', 'on', 'true', 'yes'].includes(s)) return true;
  if (['0', 'off', 'false', 'no'].includes(s)) return false;
  return dflt;
}

export function parseKioskQuery(search: string): KioskOptions {
  const q = new URLSearchParams(search);
  const theme = q.get('theme');
  return {
    tz: q.get('tz') || null,
    seconds: flag(q.get('seconds'), true),
    beep: flag(q.get('beep'), false),
    theme: theme === 'dark' || theme === 'light' ? theme : null,
  };
}

export function resolveFace(requested: string, enabled: readonly Face[], dflt: Face): Face {
  return (enabled as readonly string[]).includes(requested) ? (requested as Face) : dflt;
}

export const RELOAD_UPTIME_MS = 12 * 3_600_000;
export const RELOAD_AT = { hour: 3, minute: 17, second: 23 };

/** The first 03:17:23 wall time in tz strictly after startMs + 12 h. */
export function nextReloadAt(startMs: number, tz: string): number {
  const after = startMs + RELOAD_UPTIME_MS;
  const local = utcParts(after + zoneInfo(after, tz).offsetMinutes * 60_000);
  for (let i = 0; i < 3; i++) {
    const day = utcParts(Date.UTC(local.year, local.month - 1, local.day + i));
    const t = zonedTimeToUtc(day.year, day.month, day.day, RELOAD_AT.hour, RELOAD_AT.minute, RELOAD_AT.second, tz);
    if (t > after) return t;
  }
  return after + 86_400_000; // unreachable for real zones
}

/** The clock the nightly reload runs on: corrected time when available, else the device clock. */
export function reloadClock(sync: { read(): { nowMs: number } } | { nowMs: number }, deviceNow: () => number = Date.now): () => number {
  return () => {
    const ms = 'read' in sync ? sync.read().nowMs : sync.nowMs;
    return Number.isFinite(ms) ? ms : deviceNow();
  };
}

export interface IntervalApi {
  setInterval(fn: () => void, ms: number): unknown;
  clearInterval(h: unknown): void;
}

/**
 * Reloads once the clock passes nextReloadAt(). It polls rather than setting
 * one long timeout, so a machine that slept through the target reloads at
 * the first check after waking. Returns stop().
 */
export function createNightlyReload(o: {
  startMs: number;
  tz: string;
  now: () => number;
  timers: IntervalApi;
  reload: () => void;
  checkMs?: number;
}): () => void {
  const target = nextReloadAt(o.startMs, o.tz);
  let done = false;
  const h = o.timers.setInterval(() => {
    if (done || o.now() < target) return;
    done = true;
    o.reload();
  }, o.checkMs ?? 30_000);
  return () => {
    done = true;
    o.timers.clearInterval(h);
  };
}

interface SentinelLike {
  release(): Promise<void>;
  addEventListener(type: 'release', fn: () => void): void;
}
export interface WakeLockLike {
  request(type: 'screen'): Promise<SentinelLike>;
}
interface DocLike {
  visibilityState: string;
  addEventListener(type: 'visibilitychange', fn: () => void): void;
  removeEventListener(type: 'visibilitychange', fn: () => void): void;
}

/** Minimum spacing of re-requests after a release while visible. */
export const WAKE_RETRY_MS = 10_000;
/** Retry interval after a refused request while visible. */
export const WAKE_REFUSED_RETRY_MS = 60_000;

/**
 * Status: 'active', 'released', 'unsupported', 'insecure' or 'failed: …'.
 * The Screen Wake Lock needs a secure context, request() rejects while the
 * page is hidden, the browser drops the lock when the page is hidden, and it
 * may refuse or release it for power reasons. So the lock is (re)requested
 * whenever the page becomes visible, and when it is released while the page
 * stays visible, at most once per WAKE_RETRY_MS so that a browser that keeps
 * releasing it cannot cause a request loop. A refused request is retried
 * every WAKE_REFUSED_RETRY_MS while visible, and on the next visibility
 * change.
 */
export function createWakeLock(o: {
  wakeLock: WakeLockLike | undefined;
  secure: boolean;
  doc: DocLike;
  onStatus: (s: string) => void;
  now?: () => number;
  setTimeout?: (fn: () => void, ms: number) => unknown;
  clearTimeout?: (h: unknown) => void;
}): { stop(): void } {
  if (!o.secure) {
    o.onStatus('insecure');
    return { stop() {} };
  }
  if (!o.wakeLock) {
    o.onStatus('unsupported');
    return { stop() {} };
  }
  const api = o.wakeLock;
  const now = o.now ?? (() => performance.now());
  const setT = o.setTimeout ?? ((fn: () => void, ms: number) => globalThis.setTimeout(fn, ms));
  const clearT = o.clearTimeout ?? ((h: unknown) => globalThis.clearTimeout(h as ReturnType<typeof globalThis.setTimeout>));
  let sentinel: SentinelLike | null = null;
  let stopped = false;
  let pending = false;
  let lastRequest = -Infinity;
  let retryTimer: unknown = null;

  const retryIn = (wait: number) => {
    if (stopped || retryTimer !== null) return;
    if (wait <= 0) {
      void acquire();
      return;
    }
    retryTimer = setT(() => {
      retryTimer = null;
      void acquire();
    }, wait);
  };
  // Every path keeps requests at least WAKE_RETRY_MS apart, except a
  // visibility change, which is the user's own action.
  const retrySoon = () => retryIn(lastRequest + WAKE_RETRY_MS - now());

  const acquire = async () => {
    if (stopped || pending || sentinel || o.doc.visibilityState !== 'visible') return;
    if (retryTimer !== null) {
      clearT(retryTimer);
      retryTimer = null;
    }
    pending = true;
    lastRequest = now();
    try {
      const s = await api.request('screen');
      if (stopped) {
        void s.release().catch(() => {});
        return;
      }
      sentinel = s;
      s.addEventListener('release', () => {
        if (sentinel === s) sentinel = null;
        if (stopped) return;
        o.onStatus('released');
        if (o.doc.visibilityState === 'visible') retrySoon();
      });
      o.onStatus('active');
    } catch (err) {
      if (!stopped) {
        o.onStatus(`failed: ${err instanceof Error ? err.message : String(err)}`);
        if (o.doc.visibilityState === 'visible') retryIn(WAKE_REFUSED_RETRY_MS);
      }
    } finally {
      pending = false;
    }
  };
  const onVisibility = () => void acquire();
  o.doc.addEventListener('visibilitychange', onVisibility);
  void acquire();
  return {
    stop() {
      stopped = true;
      if (retryTimer !== null) clearT(retryTimer);
      retryTimer = null;
      o.doc.removeEventListener('visibilitychange', onVisibility);
      const s = sentinel;
      sentinel = null;
      if (s) void s.release().catch(() => {});
    },
  };
}
