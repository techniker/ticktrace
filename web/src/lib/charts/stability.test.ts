import { describe, expect, it, vi } from 'vitest';
import { busyRetry, isStale, loadedTitle, stabilityData, statsLabels, type StatsResponse } from './stability';

function resp(points: Partial<StatsResponse['points'][number]>[], extra: Partial<StatsResponse> = {}): StatsResponse {
  return {
    series: 'offset',
    stat: 'tdev',
    domain: 'monitor',
    source: 'raw',
    tau0_s: 64,
    tau0_original_s: 64,
    decimated: false,
    n: 43,
    gaps: 10,
    ci_level: 0.6826894921370859,
    approximate: true,
    interval_inferred: false,
    history_sparse: false,
    raw_capped: false,
    ref_server_id: null,
    points: points.map((p) => ({ tau_s: 64, value: 1e-9, terms: 10, ci_lo: null, ci_hi: null, ...p })),
    ...extra,
  };
}

describe('stability on log-log axes', () => {
  it('keeps positive values and their confidence intervals', () => {
    const d = stabilityData(resp([{ tau_s: 64, value: 2e-9, ci_lo: 1e-9, ci_hi: 3e-9 }]));
    expect(d.taus).toEqual([64]);
    expect(d.values).toEqual([2e-9]);
    expect(d.lo).toEqual([1e-9]);
    expect(d.hi).toEqual([3e-9]);
    expect(d.omitted).toBe(0);
  });

  it('omits values ≤ 0 or non-finite instead of putting them on a log axis', () => {
    const d = stabilityData(
      resp([
        { tau_s: 64, value: 0 },
        { tau_s: 128, value: -1e-9 },
        { tau_s: 256, value: Number.NaN },
        { tau_s: 512, value: 1e-9 },
      ]),
    );
    expect(d.values).toEqual([null, null, null, 1e-9]);
    expect(d.omitted).toBe(3);
  });

  it('omits an error bar whose lower or upper end is ≤ 0 or missing', () => {
    const d = stabilityData(
      resp([
        { tau_s: 64, value: 2e-9, ci_lo: 0, ci_hi: 3e-9 },
        { tau_s: 128, value: 2e-9, ci_lo: null, ci_hi: 3e-9 },
        { tau_s: 256, value: 2e-9, ci_lo: -1, ci_hi: -0.5 },
      ]),
    );
    expect(d.lo).toEqual([null, null, null]);
    expect(d.hi).toEqual([null, null, null]);
  });

  it('drops rows whose τ is not positive (no x position on a log axis)', () => {
    const d = stabilityData(resp([{ tau_s: 0, value: 1e-9 }, { tau_s: 64, value: 1e-9 }]));
    expect(d.taus).toEqual([64]);
    expect(d.omitted).toBe(1);
  });
});

describe('stability labels', () => {
  it('states N, τ0, gaps, the CI level and every flag the API reports', () => {
    const l = statsLabels(
      resp([], {
        decimated: true,
        tau0_s: 128,
        tau0_original_s: 64,
        interval_inferred: true,
        history_sparse: true,
        raw_capped: true,
        source: 'agg_1h',
      }),
    ).join(' | ');
    expect(l).toContain('N = 43');
    expect(l).toContain('τ0 = 128 s');
    expect(l).toContain('decimated from 64 s');
    expect(l).toContain('CI 68.3 %');
    expect(l).toContain('approximate');
    expect(l).toContain('interval inferred');
    expect(l).toContain('history sparse');
    expect(l).toContain('raw capped');
    expect(l).toContain('1 h aggregates');
  });

  it('names the raw values by what they are: per epoch, per sub-epoch interval, per SNMP poll', () => {
    expect(statsLabels(resp([])).join(' | ')).toContain('source: raw per-epoch values');
    expect(statsLabels(resp([], { tau0_s: 128, tau0_original_s: 128 })).join(' | ')).toContain(
      'source: raw per-epoch values',
    );
    const sub = statsLabels(resp([], { tau0_s: 1, tau0_original_s: 1 })).join(' | ');
    expect(sub).toContain('source: raw values sampled every 1 s');
    expect(sub).not.toContain('per-epoch');
    // A window mixing 1 s and 8 s, decimated to 8 s.
    const mixed = statsLabels(resp([], { tau0_s: 8, tau0_original_s: 1, decimated: true })).join(' | ');
    expect(mixed).toContain('τ0 = 8 s (decimated from 1 s)');
    expect(mixed).toContain('source: raw values sampled every 1 s');
    const dev = statsLabels(
      resp([], { series: 'snmp_refclock_offset', domain: 'device_internal', tau0_s: 60, tau0_original_s: 60 }),
    ).join(' | ');
    expect(dev).toContain('source: raw values, one per SNMP poll (60 s)');
    expect(dev).not.toContain('per-epoch');
  });

  it('does not claim approximation or decimation when the API does not', () => {
    const l = statsLabels(resp([], { approximate: false, gaps: 0 })).join(' | ');
    expect(l).not.toContain('approximate');
    expect(l).not.toContain('decimated');
  });
});

describe('busy retry', () => {
  it('waits Retry-After between attempts and gives up after the bound', async () => {
    const once = vi.fn(async () => ({ busy: true as const, retryAfterS: 5 }));
    const waits: number[] = [];
    const busy: number[] = [];
    const r = await busyRetry(once, {
      maxRetries: 3,
      sleep: async (ms) => void waits.push(ms),
      onBusy: (s) => void busy.push(s),
    });
    expect(r).toEqual({ busy: true, retryAfterS: 5 });
    expect(once).toHaveBeenCalledTimes(4);
    expect(waits).toEqual([5000, 5000, 5000]);
    expect(busy).toEqual([5, 5, 5]);
  });

  it('returns the data as soon as an attempt succeeds', async () => {
    let n = 0;
    const once = async () => (++n < 2 ? { busy: true as const, retryAfterS: 7 } : { busy: false as const, data: 42 });
    const waits: number[] = [];
    const r = await busyRetry(once, { maxRetries: 3, sleep: async (ms) => void waits.push(ms) });
    expect(r).toEqual({ busy: false, data: 42 });
    expect(waits).toEqual([7000]);
  });

  it('clamps an absurd Retry-After and stops when cancelled', async () => {
    const waits: number[] = [];
    let cancelled = false;
    const once = async () => ({ busy: true as const, retryAfterS: 100000 });
    const r = await busyRetry(once, {
      maxRetries: 3,
      sleep: async (ms) => {
        waits.push(ms);
        cancelled = true;
      },
      cancelled: () => cancelled,
    });
    expect(waits).toEqual([60_000]);
    expect(r).toBeNull();
  });
});

describe('stale stability data', () => {
  it('the title comes from the response, not the current selection', () => {
    expect(loadedTitle(resp([], { stat: 'mdev', series: 'delta_reference' }))).toBe(
      'modified Allan deviation (MDEV) of Δ vs reference',
    );
  });

  it('is stale whenever server, series, statistic or range differ from what was loaded', () => {
    const l = { id: 1, series: 'offset', stat: 'tdev', range: '1h' };
    expect(isStale(l, { ...l })).toBe(false);
    expect(isStale(l, { ...l, series: 'delta_reference' })).toBe(true);
    expect(isStale(l, { ...l, stat: 'mtie' })).toBe(true);
    expect(isStale(l, { ...l, range: '24h' })).toBe(true);
    expect(isStale(l, { ...l, id: 2 })).toBe(true);
  });
});
