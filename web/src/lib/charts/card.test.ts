import type uPlot from 'uplot';
import { describe, expect, it } from 'vitest';
import type { Sample } from '../api';
import type { ChartTheme } from '../palette';
import { cardSpec, cardTimeTicks, rateSeries, refclockSeries, thetaSeries } from './card';

const S = 1_000_000_000n;
const ns = (s: number) => (BigInt(s) * S).toString();

const theme: ChartTheme = {
  dark: true,
  series: ['#111111', '#222222', '#333333', '#444444', '#555555', '#666666'],
  text: '#eeeeee',
  muted: '#999999',
  rule: '#2a2f3b',
  surface: '#000000',
};

function sample(t: number, offset: number, u: number): Sample {
  return {
    t_ns: ns(t),
    offset_ns: offset,
    delay_ns: 2 * u,
    uncertainty_ns: u,
    root_delay_ns: 0,
    root_disp_ns: 0,
    stratum: 1,
    li: 0,
    refid: 'GPS',
    refid_meaning: '',
    unsync: false,
  };
}

const values = (a: uPlot.Axis, splits: number[], incr: number) =>
  (a.values as (u: unknown, s: number[], ai: number, sp: number, inc: number) => string[])(null, splits, 1, 0, incr);

describe('card charts', () => {
  it('θ: band ± u behind the line, ns ticks with units, never finer than the resolution', () => {
    const s = thetaSeries([sample(0, 1000, 600_000), sample(64, 2000, 600_000), sample(128, 3000, 600_000)], 64);
    expect(s.data).toEqual([
      [0, 64, 128],
      [1000, 2000, 3000],
      [-599_000, -598_000, -597_000],
      [601_000, 602_000, 603_000],
    ]);
    expect(s.resolution).toBe(10_000); // two digits of u = 600 µs
    const spec = cardSpec('theta', theme, () => s.resolution);
    expect(spec.bands).toHaveLength(1);
    expect(spec.bands![0].series).toEqual([3, 2]);
    expect(spec.series).toHaveLength(4);
    expect(spec.series.slice(1).every((x) => x.spanGaps === false)).toBe(true);
    const y = spec.axes![1];
    expect((y.incrs as () => number[])()[0]).toBe(10_000);
    expect(values(y, [-500_000, 0, 500_000], 500_000)).toEqual(['−500 µs', '0 µs', '+500 µs']);
    expect(spec.axes![0].grid!.stroke).toBe(theme.rule);
    expect(spec.series[1].stroke).toBe(theme.series[0]);
  });

  it('θ breaks at a missing measurement', () => {
    const s = thetaSeries([sample(0, 1, 10), sample(64, 1, 10), sample(128, 1, 10), sample(640, 1, 10)], 64);
    expect(s.gaps).toBe(1);
    expect(s.breaks).toBe(true);
    expect(s.data[1]).toContain(null);
  });

  it('req/s: joined across missing polls, plain ticks, req/s label', () => {
    const r = (t: number, v: number) => ({ t_ns: ns(t), rate: v, window_s: 60 });
    const s = rateSeries([r(0, 10), r(60, 11), r(120, 12), r(600, 13)], 60);
    expect(s.data).toEqual([
      [0, 60, 120, 600],
      [10, 11, 12, 13],
    ]);
    expect(s.gaps).toBe(0);
    expect(s.missing).toBe(7);
    expect(s.breaks).toBe(false);
    const spec = cardSpec('rate', theme, () => s.resolution);
    expect(spec.series[1].spanGaps).toBe(true);
    expect(spec.bands).toEqual([]);
    const y = spec.axes![1];
    expect(y.label).toBe('req/s');
    expect(values(y, [10, 12, 14], 2)).toEqual(['10', '12', '14']);
  });

  it('refclock offset: a device reading, joined across a missing poll; ns ticks', () => {
    const p = (t: number, v: number) => ({ t_ns: ns(t), ns: v });
    const s = refclockSeries([p(0, -3000), p(60, -2000), p(120, -1000), p(900, 0)]);
    expect(s.gaps).toBe(0);
    expect(s.breaks).toBe(false);
    expect(s.data[1]).toEqual([-3000, -2000, -1000, 0]);
    const spec = cardSpec('refclock', theme, () => s.resolution);
    expect(spec.series[1].spanGaps).toBe(true);
    expect(values(spec.axes![1], [-2000, 0], 1000)).toEqual(['−2 µs', '0 µs']);
  });

  it('time ticks are HH:MM UTC without the date line', () => {
    const t0 = Date.UTC(2026, 10, 24, 11, 0, 0) / 1000;
    expect(cardTimeTicks([t0, t0 + 900], 900)).toEqual(['11:00', '11:15']);
  });
});
