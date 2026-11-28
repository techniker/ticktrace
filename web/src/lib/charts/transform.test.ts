import { describe, expect, it } from 'vitest';
import type { AggPoint, ComparePoint, Sample } from '../api';
import { aggTable, alignTables, bandData, rawDeltaTable, rawOffsetTable, rateTable, refclockTable, splitByRef } from './transform';

const S = 1_000_000_000n;
const ns = (s: number) => (BigInt(s) * S).toString();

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

function agg(t: number, mn: number, mx: number, mind: number, minDelay = 1000): AggPoint {
  return {
    bucket_ns: ns(t),
    n: 1,
    min_ns: mn,
    max_ns: mx,
    mean_ns: String(mind),
    min_delay_offset_ns: mind,
    min_delay_ns: minDelay,
  };
}

describe('raw offset', () => {
  it('at 8 s the burst spread (4–12 s between samples) is not a gap; a missing probe is', () => {
    // Spacings as recorded from a microSync at an 8 s interval.
    const ts = [0, 8, 20, 24, 36, 42, 52, 60, 66, 78, 86];
    const t = rawOffsetTable(ts.map((x) => sample(x, 1, 1)), 8);
    expect(t.gaps).toBe(0);
    const withMiss = rawOffsetTable([...ts, 86 + 25].map((x) => sample(x, 1, 1)), 8);
    expect(withMiss.gaps).toBe(1);
  });

  it('a gap is a null row in θ and in both edges of its band', () => {
    const rows = [sample(0, 10, 5), sample(64, 11, 5), sample(128, 12, 5), sample(768, 13, 5), sample(832, 14, 5)];
    const t = rawOffsetTable(rows, 64);
    expect(t.gaps).toBe(1);
    expect(t.points).toBe(5);
    expect(t.xs).toEqual([0, 64, 128, 448, 768, 832]);
    expect(t.cols[0]).toEqual([10, 11, 12, null, 13, 14]);
    expect(t.cols[1]).toEqual([5, 6, 7, null, 8, 9]);
    expect(t.cols[2]).toEqual([15, 16, 17, null, 18, 19]);
    expect(t.u[3]).toBeNull();
  });

  it('sorts by time (exact BigInt order of t_ns)', () => {
    const t = rawOffsetTable([sample(64, 2, 1), sample(0, 1, 1)], 64);
    expect(t.cols[0]).toEqual([1, 2]);
  });
});

describe('aggregates', () => {
  it('a missing bucket breaks the min, the max and the min-delay line together', () => {
    const rows = [agg(0, 1, 5, 3), agg(60, 2, 6, 4), agg(600, 3, 7, 5), agg(660, 4, 8, 6)];
    const t = aggTable(rows, 60, 64, 'offset');
    expect(t.gaps).toBe(1);
    expect(t.cols[0]).toEqual([1, 2, null, 3, 4]);
    expect(t.cols[1]).toEqual([5, 6, null, 7, 8]);
    expect(t.cols[2]).toEqual([3, 4, null, 5, 6]);
  });

  it('64 s probes leave some 1 min buckets empty without that being a gap', () => {
    // buckets 0, 60, 180, 240: the 120 s step is normal at a 64 s cadence
    const t = aggTable([agg(0, 1, 1, 1), agg(60, 1, 1, 1), agg(180, 1, 1, 1), agg(240, 1, 1, 1)], 60, 64, 'offset');
    expect(t.gaps).toBe(0);
  });

  it('u per bucket: δmin/2 for offsets, the minimum u for Δ', () => {
    expect(aggTable([agg(0, 1, 1, 1, 800)], 60, 64, 'offset').u).toEqual([400]);
    expect(aggTable([agg(0, 1, 1, 1, 800)], 60, 64, 'delta').u).toEqual([800]);
  });

  it('splits comparison buckets per reference server, never splicing two references', () => {
    const a = { ...agg(0, 1, 1, 1), ref_server_id: 2 };
    const b = { ...agg(0, 9, 9, 9), ref_server_id: 5 };
    const c = { ...agg(60, 1, 1, 1), ref_server_id: 2 };
    const m = splitByRef([a, b, c]);
    expect([...m.keys()]).toEqual([2, 5]);
    expect(m.get(2)!.length).toBe(2);
    expect(m.get(5)!.length).toBe(1);
  });
});

describe('raw Δ', () => {
  it('a gap row (delta_ns null) stays null, and so does a missing epoch', () => {
    const p = (t: number, d: number | null, u: number | null): ComparePoint => ({
      t_ns: ns(t),
      delta_ns: d,
      u_ns: u,
      reason: d === null ? 'no reference sample' : '',
      members: 0,
      ref_server_id: 2,
    });
    const t = rawDeltaTable([p(0, 10, 2), p(64, null, null), p(128, 12, 2), p(192, 13, 2), p(640, 14, 2)], 64);
    expect(t.cols[0]).toEqual([10, null, 12, 13, null, 14]);
    expect(t.cols[1]).toEqual([8, null, 10, 11, null, 12]);
    expect(t.cols[2]).toEqual([12, null, 14, 15, null, 16]);
    expect(t.points).toBe(4);
  });

  it('a server probed every 16 s still has one Δ per 64 s epoch: no gaps', () => {
    const p = (t: number, d: number) => ({ t_ns: ns(t), delta_ns: d, u_ns: 1, reason: '', members: 4, ref_server_id: null });
    const t = rawDeltaTable([p(0, 1), p(64, 2), p(128, 3), p(192, 4)], 16);
    expect(t.cols[0]).toEqual([1, 2, 3, 4]);
    expect(t.gaps).toBe(0);
  });
});

describe('alignment of several series', () => {
  it('marks missing alignment points undefined where a series has no gap', () => {
    const a = { xs: [0, 64, 128], cols: [[1, 2, 3]] };
    const b = { xs: [32, 64], cols: [[7, 8]] };
    const r = alignTables([a, b]);
    expect(r.xs).toEqual([0, 32, 64, 128]);
    expect(r.cols[0]).toEqual([1, undefined, 2, 3]);
    expect(r.cols[1]).toEqual([undefined, 7, 8, undefined]);
  });

  it('null-expands a gap over the other series’ x values inside it (P … Q)', () => {
    // A: P at 0, outage (marker at 320), Q at 640. B has points inside the outage.
    const a = { xs: [0, 320, 640], cols: [[1, null, 3], [0, null, 2], [2, null, 4]] };
    const b = { xs: [64, 128, 192, 448, 512, 704], cols: [[5, 5, 5, 5, 5, 5]] };
    const r = alignTables([a, b]);
    expect(r.xs).toEqual([0, 64, 128, 192, 320, 448, 512, 640, 704]);
    // from just after P to just before Q: null in the line and both band edges
    for (const c of [0, 1, 2]) {
      expect(r.cols[c].slice(1, 7)).toEqual([null, null, null, null, null, null]);
      expect(r.cols[c][0]).not.toBeNull();
      expect(r.cols[c][7]).not.toBeNull();
    }
    // after Q (no gap there) alignment holes stay undefined
    expect(r.cols[0][8]).toBeUndefined();
    // B is untouched: its own values, undefined at A's points
    expect(r.cols[3]).toEqual([undefined, 5, 5, 5, undefined, 5, 5, undefined, 5]);
  });

  it('band data of interleaved groups is null-expanded too', () => {
    const p = (t: number, d: number): ComparePoint => ({
      t_ns: ns(t), delta_ns: d, u_ns: 1, reason: '', members: 0, ref_server_id: 2,
    });
    const a = rawDeltaTable([p(0, 1), p(64, 1), p(640, 1), p(704, 1)], 64);
    const b = rawDeltaTable([p(32, 2), p(96, 2), p(160, 2), p(224, 2), p(288, 2), p(352, 2), p(416, 2), p(480, 2), p(544, 2), p(608, 2), p(672, 2)], 64);
    const bd = bandData([{ label: 'A', table: a, kind: 'raw' }, { label: 'B', table: b, kind: 'raw' }]);
    const xs = bd.data[0] as number[];
    for (const c of [1, 2, 3]) {
      xs.forEach((x, i) => {
        if (x > 64 && x < 640) expect(bd.data[c][i]).toBeNull();
      });
    }
  });
});

describe('device series', () => {
  it('request rates are joined where a poll is missing, and the missing polls counted', () => {
    const r = (t: number, v: number) => ({ t_ns: ns(t), rate: v, window_s: 60 });
    const t = rateTable([r(0, 1), r(60, 2), r(120, 3), r(600, 4)]);
    expect(t.cols[0]).toEqual([1, 2, 3, 4]);
    expect(t.gaps).toBe(0);
    expect(t.missing).toBe(7);
    expect(t.points).toBe(4);
  });

  it('refclock offsets are joined where a poll is missing, and the missing polls counted', () => {
    const p = (t: number, v: number) => ({ t_ns: ns(t), ns: v });
    const t = refclockTable([p(0, 1), p(60, 2), p(120, 3), p(900, 4)]);
    expect(t.gaps).toBe(0);
    expect(t.cols[0]).toEqual([1, 2, 3, 4]);
    expect(t.missing).toBe(12);
  });

  it('refclock offsets are joined even when the poll interval was shortened later', () => {
    // 60 s polls, then 30 s polls: no point is isolated.
    const p = (t: number, v: number) => ({ t_ns: ns(t), ns: v });
    const t = refclockTable([p(0, 1), p(60, 2), p(120, 3), p(180, 4), p(210, 5), p(240, 6), p(270, 7)]);
    expect(t.gaps).toBe(0);
    expect(t.cols[0]).toEqual([1, 2, 3, 4, 5, 6, 7]);
  });
});

describe('band groups', () => {
  it('orders aggregate columns as line, low, high and keeps gap rows null in all three', () => {
    const t = aggTable([agg(0, 1, 5, 3), agg(600, 2, 6, 4)], 60, 64, 'offset');
    const b = bandData([{ label: 'A', table: t, kind: 'agg' }]);
    expect(b.data[0]).toEqual([0, 300, 600]);
    expect(b.data[1]).toEqual([3, null, 4]); // minimum-delay line
    expect(b.data[2]).toEqual([1, null, 2]); // min
    expect(b.data[3]).toEqual([5, null, 6]); // max
    expect(b.gaps).toBe(1);
    expect(b.points).toBe(2);
  });
});
