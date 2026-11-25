import { describe, expect, it } from 'vitest';
import { deviceLine, formatBound, formatOffset, newFrame, updateFrame } from './clockframe';

describe('formatBound', () => {
  it('rounds up, never down, to the shown resolution', () => {
    expect(formatBound(3.1)).toBe('3.1 ms');
    expect(formatBound(3.11)).toBe('3.2 ms');
    expect(formatBound(0.1)).toBe('0.1 ms');
    expect(formatBound(0.1000001)).toBe('0.2 ms');
    expect(formatBound(99.91)).toBe('100 ms');
    expect(formatBound(123.2)).toBe('124 ms');
    expect(formatBound(2500)).toBe('2500 ms');
    // Sums of the bound's terms carry binary floating-point noise
    // (0.1 + 0.2 + 0.4 = 0.7000000000000001): no spurious step up.
    expect(formatBound(0.1 + 0.2 + 0.4)).toBe('0.7 ms');
    expect(formatBound(0.7)).toBe('0.7 ms');
    expect(formatBound(100 + 4 + 1.1 - 0.1)).toBe('105 ms');
    // ... but a value truly above the step still rounds up.
    expect(formatBound(0.7 + 1e-8)).toBe('0.8 ms');
    expect(formatBound(105 + 1e-6)).toBe('106 ms');
  });

  // The 1e-9 ms tolerance is the epsilon that absorbs floating-point noise;
  // it is far below any physical meaning.
  it('the shown number is never below the bound', () => {
    for (let i = 0; i < 5000; i++) {
      const u = 0.1 + Math.random() * 300;
      expect(Number.parseFloat(formatBound(u))).toBeGreaterThanOrEqual(u);
    }
    // Values a hair above a step, where an epsilon could round down.
    for (let k = 1; k < 3000; k++) {
      for (const u of [k / 10 + 1e-12, k / 10 + 1e-8, k / 10 - 1e-12, k + 1e-9, k + 1e-6]) {
        expect(Number.parseFloat(formatBound(u))).toBeGreaterThanOrEqual(u - 1e-9);
      }
    }
  });
});

describe('formatOffset', () => {
  it('is signed with a true minus and 0.1 ms resolution', () => {
    expect(formatOffset(12.44)).toBe('+12.4 ms');
    expect(formatOffset(-12.44)).toBe('−12.4 ms');
    expect(formatOffset(-0.01)).toBe('+0.0 ms');
  });
});

describe('updateFrame', () => {
  it('in synced state shows the corrected time rounded to the ms, with the rounding in the bound', () => {
    const f = newFrame();
    updateFrame(f, { state: 'synced', nowMs: 1_000_000.4, uncertaintyMs: 2 }, 1_000_013);
    expect(f.corrected).toBe(true);
    expect(f.ms).toBe(1_000_000);
    expect(f.u).toBe(2.5); // read() bound + half the 1 ms display step
    // Date.now() is truncated to whole ms: its centre is +0.5 ms.
    expect(f.deviceOffset).toBeCloseTo(13.1, 9);
    expect(f.deviceU).toBeCloseTo(2.55, 9); // + 0.5 (Date.now step) + 0.05 (0.1 ms display step)
    expect(deviceLine(f)).toBe('Your device: offset +13.1 ms ± 2.6 ms');
  });

  it('stale is still corrected; the line carries only the signed offset and its bound', () => {
    const f = newFrame();
    updateFrame(f, { state: 'stale', nowMs: 5000, uncertaintyMs: 20 }, 4990);
    expect(f.corrected).toBe(true);
    expect(f.state).toBe('stale');
    expect(deviceLine(f)).toBe('Your device: offset −9.5 ms ± 20.6 ms');
    updateFrame(f, { state: 'synced', nowMs: 5000, uncertaintyMs: 1 }, 4900);
    expect(deviceLine(f)).toBe('Your device: offset −99.5 ms ± 1.6 ms');
  });

  it('while syncing or resyncing falls back to device time with no bound and no offset', () => {
    const f = newFrame();
    for (const state of ['syncing', 'resync'] as const) {
      updateFrame(f, { state, nowMs: NaN, uncertaintyMs: Infinity }, 1234.9);
      expect(f.corrected).toBe(false);
      expect(f.ms).toBe(1234.9);
      expect(f.u).toBeNaN();
      expect(f.deviceOffset).toBeNaN();
      expect(deviceLine(f)).toBe('Your device: offset —');
    }
  });
});
