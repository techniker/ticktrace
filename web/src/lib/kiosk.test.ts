import { describe, expect, it, vi } from 'vitest';
import { createNightlyReload, createWakeLock, nextReloadAt, parseKioskQuery, reloadClock, resolveFace } from './kiosk';

const at = (iso: string) => Date.parse(iso);

describe('parseKioskQuery', () => {
  it('defaults: no tz, seconds on, beep off, no theme', () => {
    expect(parseKioskQuery('')).toEqual({ tz: null, seconds: true, beep: false, theme: null });
  });

  it('reads every option', () => {
    expect(parseKioskQuery('?tz=Asia/Tokyo&seconds=off&beep=on&theme=light')).toEqual({
      tz: 'Asia/Tokyo', seconds: false, beep: true, theme: 'light',
    });
    expect(parseKioskQuery('?theme=dark').theme).toBe('dark');
  });

  it('seconds and beep accept 1/0, on/off, true/false, yes/no; anything else keeps the default', () => {
    for (const v of ['0', 'off', 'false', 'no', 'OFF']) expect(parseKioskQuery(`?seconds=${v}`).seconds).toBe(false);
    for (const v of ['1', 'on', 'true', 'yes', '', 'maybe']) expect(parseKioskQuery(`?seconds=${v}`).seconds).toBe(true);
    for (const v of ['1', 'on', 'true', 'yes']) expect(parseKioskQuery(`?beep=${v}`).beep).toBe(true);
    for (const v of ['0', 'off', 'maybe']) expect(parseKioskQuery(`?beep=${v}`).beep).toBe(false);
  });

  it('ignores an unknown theme and an empty tz', () => {
    expect(parseKioskQuery('?theme=blue&tz=').theme).toBeNull();
    expect(parseKioskQuery('?tz=').tz).toBeNull();
  });
});

describe('resolveFace', () => {
  it('uses the requested face when enabled, else the default', () => {
    expect(resolveFace('analog', ['digital', 'analog'], 'digital')).toBe('analog');
    expect(resolveFace('led', ['digital', 'analog'], 'analog')).toBe('analog');
    expect(resolveFace('sbb', ['digital', 'analog', 'led'], 'led')).toBe('led');
  });
});

describe('nextReloadAt', () => {
  const tz = 'Europe/Berlin';
  it('is the first 03:17:23 local after 12 h of uptime', () => {
    // 15:00 local start: 12 h later is 03:00, so 03:17:23 the same night.
    expect(nextReloadAt(at('2026-11-23T14:00:00Z'), tz)).toBe(at('2026-11-24T02:17:23Z'));
    // 15:30 local start: 12 h later is 03:30, past 03:17:23, so the next night.
    expect(nextReloadAt(at('2026-11-23T14:30:00Z'), tz)).toBe(at('2026-11-25T02:17:23Z'));
    // 02:00 local start: 12 h later is 14:00, so the following night.
    expect(nextReloadAt(at('2026-11-24T01:00:00Z'), tz)).toBe(at('2026-11-25T02:17:23Z'));
  });

  it('follows the zone across the spring-forward night', () => {
    // 13:00 CET on 03-28; 12 h later is 01:00 CET on 03-29; 03:17:23 is CEST then.
    expect(nextReloadAt(at('2026-03-28T12:00:00Z'), tz)).toBe(at('2026-03-29T01:17:23Z'));
  });

  it('works in other zones', () => {
    expect(nextReloadAt(at('2026-11-23T00:00:00Z'), 'UTC')).toBe(at('2026-11-24T03:17:23Z'));
    expect(nextReloadAt(at('2026-11-23T00:00:00Z'), 'Asia/Tokyo')).toBe(at('2026-11-23T18:17:23Z')); // 09:00 JST + 12 h = 21:00 JST
  });
});

describe('reloadClock', () => {
  it('uses the corrected time when finite, else the device clock', () => {
    expect(reloadClock({ nowMs: 1234.5 }, () => 99)()).toBe(1234.5);
    expect(reloadClock({ nowMs: NaN }, () => 99)()).toBe(99);
  });
});

describe('createNightlyReload', () => {
  function fake(start: number) {
    let t = start;
    const ticks: (() => void)[] = [];
    return {
      now: () => t,
      set: (v: number) => (t = v),
      timers: {
        setInterval: (fn: () => void) => {
          ticks.push(fn);
          return ticks.length;
        },
        clearInterval: vi.fn(),
      },
      tick: () => ticks.forEach((f) => f()),
    };
  }

  it('reloads once, at the first check on or after the target, even after a sleep', () => {
    const start = at('2026-11-23T14:00:00Z');
    const c = fake(start);
    const reload = vi.fn();
    const stop = createNightlyReload({ startMs: start, tz: 'Europe/Berlin', now: c.now, timers: c.timers, reload });
    c.set(at('2026-11-24T02:17:22Z'));
    c.tick();
    expect(reload).not.toHaveBeenCalled();
    c.set(at('2026-11-24T05:00:00Z')); // asleep through the target
    c.tick();
    expect(reload).toHaveBeenCalledTimes(1);
    c.tick();
    expect(reload).toHaveBeenCalledTimes(1);
    stop();
    expect(c.timers.clearInterval).toHaveBeenCalled();
  });

  it('does nothing after stop()', () => {
    const start = at('2026-11-23T14:00:00Z');
    const c = fake(start);
    const reload = vi.fn();
    const stop = createNightlyReload({ startMs: start, tz: 'UTC', now: c.now, timers: c.timers, reload });
    stop();
    c.set(at('2026-12-01T00:00:00Z'));
    c.tick();
    expect(reload).not.toHaveBeenCalled();
  });
});

describe('createWakeLock', () => {
  class Doc extends EventTarget {
    visibilityState = 'visible';
  }
  class Sentinel extends EventTarget {
    released = false;
    release = vi.fn(async () => {
      this.released = true;
      this.dispatchEvent(new Event('release'));
    });
  }
  const flush = () => new Promise((r) => setTimeout(r, 0));

  it('reports unsupported without the API or outside a secure context', () => {
    const s: string[] = [];
    createWakeLock({ wakeLock: undefined, secure: true, doc: new Doc(), onStatus: (x) => s.push(x) });
    createWakeLock({ wakeLock: { request: vi.fn() }, secure: false, doc: new Doc(), onStatus: (x) => s.push(x) });
    expect(s).toEqual(['unsupported', 'insecure']);
  });

  it('acquires, re-acquires when visible again after a release, and releases on stop', async () => {
    const doc = new Doc();
    const sentinels: Sentinel[] = [];
    const request = vi.fn(async () => {
      const x = new Sentinel();
      sentinels.push(x);
      return x;
    });
    const s: string[] = [];
    const wl = createWakeLock({ wakeLock: { request }, secure: true, doc, onStatus: (x) => s.push(x) });
    await flush();
    expect(request).toHaveBeenCalledWith('screen');
    expect(s.at(-1)).toBe('active');

    doc.visibilityState = 'hidden';
    sentinels[0].dispatchEvent(new Event('release')); // the browser drops it when hidden
    doc.dispatchEvent(new Event('visibilitychange'));
    await flush();
    expect(request).toHaveBeenCalledTimes(1); // not while hidden
    expect(s.at(-1)).toBe('released');

    doc.visibilityState = 'visible';
    doc.dispatchEvent(new Event('visibilitychange'));
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
    expect(s.at(-1)).toBe('active');

    wl.stop();
    expect(sentinels[1].release).toHaveBeenCalled();
    doc.dispatchEvent(new Event('visibilitychange'));
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
  });

  it('reports a rejected request (e.g. power saving) and retries on the next visible', async () => {
    const doc = new Doc();
    const request = vi.fn().mockRejectedValueOnce(new DOMException('battery low', 'NotAllowedError')).mockResolvedValue(new Sentinel());
    const s: string[] = [];
    createWakeLock({ wakeLock: { request }, secure: true, doc, onStatus: (x) => s.push(x) });
    await flush();
    expect(s.at(-1)).toBe('failed: battery low');
    doc.dispatchEvent(new Event('visibilitychange'));
    await flush();
    expect(s.at(-1)).toBe('active');
  });

  it('re-requests after a release while still visible, at most once per 10 s', async () => {
    const doc = new Doc();
    let t = 0;
    const timers: { due: number; fn: () => void }[] = [];
    const sentinels: Sentinel[] = [];
    const request = vi.fn(async () => {
      const x = new Sentinel();
      sentinels.push(x);
      return x;
    });
    const s: string[] = [];
    const wl = createWakeLock({
      wakeLock: { request },
      secure: true,
      doc,
      onStatus: (x) => s.push(x),
      now: () => t,
      setTimeout: (fn, ms) => {
        const e = { due: t + ms, fn };
        timers.push(e);
        return e;
      },
      clearTimeout: (h) => {
        const i = timers.indexOf(h as (typeof timers)[number]);
        if (i >= 0) timers.splice(i, 1);
      },
    });
    const advance = async (ms: number) => {
      t += ms;
      for (const e of timers.filter((e) => e.due <= t)) {
        timers.splice(timers.indexOf(e), 1);
        e.fn();
      }
      await flush();
    };
    await flush();
    expect(request).toHaveBeenCalledTimes(1);

    // Released 20 s after the request while visible: re-requested at once.
    await advance(20_000);
    sentinels[0].dispatchEvent(new Event('release'));
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
    expect(s.at(-1)).toBe('active');

    // Released again 1 s later: waits until 10 s after the last request.
    await advance(1_000);
    sentinels[1].dispatchEvent(new Event('release'));
    await flush();
    expect(request).toHaveBeenCalledTimes(2);
    expect(s.at(-1)).toBe('released');
    await advance(8_999);
    expect(request).toHaveBeenCalledTimes(2);
    await advance(1);
    expect(request).toHaveBeenCalledTimes(3);
    expect(s.at(-1)).toBe('active');

    // A UA that keeps refusing gets one attempt per 10 s, no loop.
    request.mockRejectedValue(new DOMException('power', 'NotAllowedError'));
    await advance(10_000);
    sentinels[2].dispatchEvent(new Event('release'));
    await flush();
    expect(request).toHaveBeenCalledTimes(4);
    expect(s.at(-1)).toBe('failed: power');
    await advance(30_000);
    expect(request).toHaveBeenCalledTimes(4); // no loop: the refusal retry waits 60 s
    await advance(30_000);
    expect(request).toHaveBeenCalledTimes(5); // 60 s after the refusal
    expect(s.at(-1)).toBe('failed: power');
    await advance(60_000);
    expect(request).toHaveBeenCalledTimes(6);

    // Hidden: a release does not re-request; stop() cancels a pending retry.
    request.mockResolvedValue(new Sentinel());
    doc.dispatchEvent(new Event('visibilitychange'));
    await flush();
    expect(request).toHaveBeenCalledTimes(7);
    expect(s.at(-1)).toBe('active');
    const last = (await request.mock.results[6].value) as Sentinel;
    await advance(1_000);
    last.dispatchEvent(new Event('release'));
    await flush();
    expect(timers.length).toBe(1);
    wl.stop();
    expect(timers.length).toBe(0);
  });

  it('does not re-request on a release while hidden', async () => {
    const doc = new Doc();
    const sentinel = new Sentinel();
    const request = vi.fn(async () => sentinel);
    createWakeLock({ wakeLock: { request }, secure: true, doc, onStatus: () => {} });
    await flush();
    doc.visibilityState = 'hidden';
    sentinel.dispatchEvent(new Event('release'));
    await flush();
    expect(request).toHaveBeenCalledTimes(1);
  });

  it('after a refusal while visible retries every 60 s until granted; not while hidden', async () => {
    const doc = new Doc();
    let t = 0;
    const timers: { due: number; fn: () => void }[] = [];
    const request = vi
      .fn()
      .mockRejectedValueOnce(new DOMException('power', 'NotAllowedError'))
      .mockRejectedValueOnce(new DOMException('power', 'NotAllowedError'))
      .mockResolvedValue(new Sentinel());
    const s: string[] = [];
    createWakeLock({
      wakeLock: { request },
      secure: true,
      doc,
      onStatus: (x) => s.push(x),
      now: () => t,
      setTimeout: (fn, ms) => {
        const e = { due: t + ms, fn };
        timers.push(e);
        return e;
      },
      clearTimeout: (h) => {
        const i = timers.indexOf(h as (typeof timers)[number]);
        if (i >= 0) timers.splice(i, 1);
      },
    });
    const advance = async (ms: number) => {
      t += ms;
      for (const e of timers.filter((e) => e.due <= t)) {
        timers.splice(timers.indexOf(e), 1);
        e.fn();
      }
      await flush();
    };
    await flush();
    expect(s.at(-1)).toBe('failed: power');
    await advance(59_999);
    expect(request).toHaveBeenCalledTimes(1);
    await advance(1);
    expect(request).toHaveBeenCalledTimes(2);
    expect(s.at(-1)).toBe('failed: power');
    doc.visibilityState = 'hidden';
    await advance(60_000);
    expect(request).toHaveBeenCalledTimes(2); // hidden: the retry is skipped
    doc.visibilityState = 'visible';
    doc.dispatchEvent(new Event('visibilitychange'));
    await flush();
    expect(request).toHaveBeenCalledTimes(3);
    expect(s.at(-1)).toBe('active');
    expect(timers.length).toBe(0);
  });
});
