import { describe, expect, it } from 'vitest';
import {
  axisIncrs,
  formatAxisPlain,
  plainIncrs,
  formatTimeTicks,
  nsAxisRange,
  formatAxisNs,
  formatCount,
  formatExactNs,
  formatRange,
  formatSig,
  formatUncertain,
  liMeaning,
  nsToMs,
  relTime,
  resolutionFor,
  utcString,
} from './format';

describe('θ ± u', () => {
  it('uses two significant digits of u and rounds u up, θ to the same resolution', () => {
    // u = 1543 ns → resolution 100 ns → u shown as 1.6 µs (up), θ 123456 → 123.5 µs
    expect(formatUncertain(123_456, 1543).text).toBe('+123.5 ± 1.6 µs');
  });

  it('never rounds u down, even by one unit of the last digit', () => {
    expect(formatUncertain(0, 1501).u).toBe('1.6');
    expect(formatUncertain(0, 1500).u).toBe('1.5');
    // 9.91 µs at resolution 0.1 µs → 10.0 µs, not 9.9
    expect(formatUncertain(5_000, 9_901).text).toBe('+5.0 ± 10.0 µs');
  });

  it('uses the unit of the larger of |θ| and u and keeps u resolution', () => {
    // θ 12.345678 ms with u 950 ns → resolution 10 ns = 0.00001 ms
    // θ rounds by 2 ns to 12 345 680, so u is padded to 952 → 960 ns.
    expect(formatUncertain(12_345_678, 950).text).toBe('+12.34568 ± 0.00096 ms');
    expect(formatUncertain(-2_500_000, 750_000).text).toBe('−2.50 ± 0.75 ms');
  });

  it('small values stay in whole ns', () => {
    expect(formatUncertain(-3, 7).text).toBe('−3 ± 7 ns');
    expect(formatUncertain(42, 15).text).toBe('+42 ± 15 ns');
    expect(formatUncertain(0, 15).text).toBe('0 ± 15 ns');
  });

  it('a zero or missing uncertainty falls back to 1 ns resolution', () => {
    expect(resolutionFor(0)).toBe(1);
    expect(formatUncertain(1234, 0).text).toBe('+1.234 ± 0.000 µs');
  });

  it('seconds', () => {
    expect(formatUncertain(1_500_000_000, 20_000_000).text).toBe('+1.500 ± 0.020 s');
  });

  it('pads u by the rounding of θ, so the shown interval contains the measured one', () => {
    // θ = 123 456 ns → 120 µs (off by 3 456 ns); 600 000 + 3 456 → 610 µs.
    expect(formatUncertain(123_456, 600_000).text).toBe('+120 ± 610 µs');
    // u already a multiple of the 100 ns step and θ off by half a step
    // (1 050 → 1 100): u gains one step.
    expect(formatUncertain(1_050, 1_000).text).toBe('+1.1 ± 1.1 µs');
    expect(formatUncertain(-1_050, 1_000).text).toBe('−1.1 ± 1.1 µs');
    // θ on the grid: nothing to pad.
    expect(formatUncertain(120_000, 600_000).text).toBe('+120 ± 600 µs');
  });

  it('property: [θ′ − u′, θ′ + u′] ⊇ [θ − u, θ + u], θ′ is θ to the nearest step, u′ < u + |θ − θ′| + step', () => {
    const EXP: Record<string, number> = { ns: 0, 'µs': 3, ms: 6, s: 9 };
    // Exact decimal → integer ns (BigInt), from the shown digits and unit.
    const toNs = (dec: string, unit: string): bigint => {
      const neg = dec.startsWith('−');
      const d = dec.replace(/^[+−]/, '');
      const [int, frac = ''] = d.split('.');
      const e = EXP[unit];
      if (frac.length > e) throw new Error(`more decimals than the unit has: ${dec} ${unit}`);
      const v = BigInt(int + frac.padEnd(e, '0'));
      return neg ? -v : v;
    };
    let seed = 0x5eed;
    const rnd = () => {
      seed = (seed * 1_103_515_245 + 12_345) % 2_147_483_648;
      return seed / 2_147_483_648;
    };
    for (let i = 0; i < 20_000; i++) {
      const theta = Math.round((rnd() - 0.5) * 10 ** (rnd() * 12));
      const u = Math.floor(10 ** (rnd() * 10));
      const f = formatUncertain(theta, u);
      const ts = toNs(f.value, f.unit);
      const us = toNs(f.u, f.unit);
      const r = BigInt(resolutionFor(u));
      const t = BigInt(theta);
      const ub = BigInt(u);
      const ctx = `θ=${theta} u=${u} → ${f.text}`;
      expect(ts - us <= t - ub, ctx).toBe(true);
      expect(ts + us >= t + ub, ctx).toBe(true);
      const off = t > ts ? t - ts : ts - t;
      expect(2n * off <= r, ctx).toBe(true);
      expect(us < ub + off + r, ctx).toBe(true);
    }
  });
});

describe('ranges at the resolution of u', () => {
  it('rounds min and max like θ, at two significant digits of the largest u', () => {
    // u = 610 µs → resolution 10 µs: 123.456 and 127.456 µs read 120 and 130
    expect(formatRange(123_456, 127_456, 610_000)).toBe('+120 to +130 µs');
    expect(formatRange(-50_000, -48_500, 400_000)).toBe('−50 to −50 µs');
    // u = 1.5 µs → 0.1 µs
    expect(formatRange(-1234, 5678, 1500)).toBe('−1.2 to +5.7 µs');
  });

  it('is never finer than formatUncertain for the same u', () => {
    expect(formatRange(123_456, 123_456, 600_000)).toBe(`${formatUncertain(123_456, 600_000).value} to ${formatUncertain(123_456, 600_000).value} µs`);
  });
});

describe('magnitudes and exact values', () => {
  it('formatSig rounds to significant digits in a readable unit', () => {
    expect(formatSig(1_234_567)).toBe('1.23 ms');
    expect(formatSig(15_000)).toBe('15.0 µs');
    expect(formatSig(812)).toBe('812 ns');
    expect(formatSig(0)).toBe('0 ns');
  });

  it('formatSig does not gain a digit when rounding carries', () => {
    expect(formatSig(999_500)).toBe('1.00 ms');
    expect(formatSig(99_950)).toBe('100 µs');
    expect(formatSig(999)).toBe('999 ns');
  });

  it('formatExactNs keeps every digit of a device-reported value', () => {
    expect(formatExactNs(-3000)).toBe('−3 µs');
    expect(formatExactNs(1_234_567)).toBe('+1.234567 ms');
    expect(formatExactNs(0)).toBe('0 ns');
  });

  it('formatCount', () => {
    expect(formatCount(12.3456)).toBe('12.3');
    expect(formatCount(1234.5)).toBe('1230');
    expect(formatCount(0)).toBe('0');
  });
});

describe('protocol meanings and times', () => {
  it('LI meanings per RFC 5905', () => {
    expect(liMeaning(0)).toBe('no warning');
    expect(liMeaning(1)).toMatch(/61 seconds/);
    expect(liMeaning(2)).toMatch(/59 seconds/);
    expect(liMeaning(3)).toMatch(/unsynchronized/);
  });

  it('ns strings convert exactly to ms', () => {
    expect(nsToMs('1800000000123456789')).toBe(1_800_000_000_123);
  });

  it('absolute UTC and relative times', () => {
    expect(utcString(Date.UTC(2026, 10, 24, 9, 5, 7))).toBe('2026-11-24 09:05:07 UTC');
    const now = Date.UTC(2026, 10, 24, 12);
    expect(relTime(now - 12_000, now)).toBe('12 s ago');
    expect(relTime(now - 5 * 60_000, now)).toBe('5 min ago');
    expect(relTime(now - 3 * 3_600_000, now)).toBe('3 h ago');
    expect(relTime(now - 2 * 86_400_000, now)).toBe('2 d ago');
    expect(relTime(now + 5000, now)).toBe('0 s ago');
  });
});

describe('chart axes never show more digits than the data supports', () => {
  it('tick increments start at the resolution', () => {
    const inc = axisIncrs(10_000);
    expect(inc[0]).toBe(10_000);
    expect(inc).toContain(20_000);
    expect(inc).toContain(50_000);
    expect(inc.every((v) => v >= 10_000)).toBe(true);
    expect(axisIncrs(1)[0]).toBe(1);
  });

  it('formats ticks in one unit with the decimals of the increment', () => {
    expect(formatAxisNs([-20_000, 0, 20_000, 40_000], 20_000)).toEqual(['−20 µs', '0 µs', '+20 µs', '+40 µs']);
    expect(formatAxisNs([1_000_000, 1_500_000], 500_000)).toEqual(['+1.0 ms', '+1.5 ms']);
    // float noise in the splits does not leak digits
    expect(formatAxisNs([0.1 + 0.2, 100.00000001], 100)).toEqual(['0 ns', '+100 ns']);
  });
});

describe('time axis ticks are UTC, 24 h', () => {
  const t0 = Date.UTC(2026, 10, 24, 23, 30) / 1000;
  it('shows HH:MM and the date at the first tick and at day changes', () => {
    expect(formatTimeTicks([t0, t0 + 900, t0 + 1800], 900)).toEqual(['23:30\n11-24', '23:45', '00:00\n11-25']);
  });
  it('shows seconds below a one-minute step, dates for day steps', () => {
    expect(formatTimeTicks([t0 + 10], 10)).toEqual(['23:30:10\n11-24']);
    expect(formatTimeTicks([t0, t0 + 86_400], 86_400)).toEqual(['11-24\n2026', '11-25']);
  });
});

describe('ns axis range', () => {
  it('is at least four resolution steps wide so ticks exist', () => {
    const [lo, hi] = nsAxisRange(123_000, 127_000, 10_000);
    expect(hi - lo).toBeGreaterThanOrEqual(40_000);
    expect(lo % 10_000).toBe(0);
    expect(lo).toBeLessThanOrEqual(123_000);
    expect(hi).toBeGreaterThanOrEqual(127_000);
  });
  it('pads a wide range and snaps it to the resolution', () => {
    expect(nsAxisRange(-1000, 1000, 10)).toEqual([-1100, 1100]);
  });
});

describe('plain axes (req/s) stay at the data resolution', () => {
  it('starts the increments at the resolution', () => {
    // one request in a 60 s window: 1/60 req/s
    const inc = plainIncrs(1 / 60);
    expect(inc[0]).toBe(0.02);
    expect(inc).not.toContain(0.01);
  });
  it('formats ticks with the decimals of the increment', () => {
    expect(formatAxisPlain([10, 10.5, 11.0000001], 0.5)).toEqual(['10.0', '10.5', '11.0']);
    expect(formatAxisPlain([0, 20], 20)).toEqual(['0', '20']);
  });
});
