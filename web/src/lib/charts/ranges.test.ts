import { describe, expect, it } from 'vitest';
import {
  RANGES,
  RAW_CAP_MS,
  comparisonUrl,
  matrixUrl,
  offsetUrl,
  rawOnlyWindow,
  refclockUrl,
  reqrateUrl,
  sourceFor,
  statsUrl,
} from './ranges';

const NOW = Date.UTC(2026, 10, 24, 12, 0, 30); // not on an epoch boundary
const H = 3_600_000;
const D = 24 * H;

function q(url: string): URLSearchParams {
  return new URL(url, 'http://x').searchParams;
}
function spanMs(url: string): number {
  const p = q(url);
  return Date.parse(p.get('to')!) - Date.parse(p.get('from')!);
}

describe('range to source', () => {
  it('offers exactly 1h, 24h, 7d, 30d and 1y', () => {
    expect(RANGES).toEqual(['1h', '24h', '7d', '30d', '1y']);
  });

  it('uses raw data up to 24 h, 1 min aggregates up to 30 d and 1 h aggregates for 1 y', () => {
    expect(sourceFor('1h')).toEqual({ kind: 'raw' });
    expect(sourceFor('24h')).toEqual({ kind: 'raw' });
    expect(sourceFor('7d')).toEqual({ kind: 'agg', bucket: '1m', bucketS: 60 });
    expect(sourceFor('30d')).toEqual({ kind: 'agg', bucket: '1m', bucketS: 60 });
    expect(sourceFor('1y')).toEqual({ kind: 'agg', bucket: '1h', bucketS: 3600 });
  });
});

describe('range to endpoint', () => {
  it('offset: raw samples for 1h/24h, samples/agg with the bucket otherwise', () => {
    expect(offsetUrl(3, '1h', NOW)).toMatch(/^\/api\/v1\/servers\/3\/samples\?/);
    expect(spanMs(offsetUrl(3, '1h', NOW))).toBe(H);
    expect(spanMs(offsetUrl(3, '24h', NOW))).toBe(D);
    const w = offsetUrl(3, '7d', NOW);
    expect(w).toMatch(/^\/api\/v1\/servers\/3\/samples\/agg\?/);
    expect(q(w).get('bucket')).toBe('1m');
    expect(spanMs(w)).toBe(7 * D);
    expect(q(offsetUrl(3, '30d', NOW)).get('bucket')).toBe('1m');
    expect(spanMs(offsetUrl(3, '30d', NOW))).toBe(30 * D);
    const y = offsetUrl(3, '1y', NOW);
    expect(q(y).get('bucket')).toBe('1h');
    expect(spanMs(y)).toBe(365 * D);
    expect(Date.parse(q(y).get('to')!)).toBe(NOW);
  });

  it('comparison: raw Δ for 1h/24h, comparison/agg otherwise; the mode is left to the server', () => {
    expect(comparisonUrl(3, '24h', NOW)).toMatch(/^\/api\/v1\/servers\/3\/comparison\?/);
    const a = comparisonUrl(3, '30d', NOW);
    expect(a).toMatch(/^\/api\/v1\/servers\/3\/comparison\/agg\?/);
    expect(q(a).get('bucket')).toBe('1m');
    expect(q(a).has('mode')).toBe(false);
  });

  it('every request stays within the API caps (7 d raw, 31 d for 1 min, 3660 d for 1 h)', () => {
    for (const r of RANGES) {
      const src = sourceFor(r);
      const cap = src.kind === 'raw' ? RAW_CAP_MS : src.bucket === '1m' ? 31 * D : 3660 * D;
      expect(spanMs(offsetUrl(1, r, NOW))).toBeLessThanOrEqual(cap);
      expect(spanMs(comparisonUrl(1, r, NOW))).toBeLessThanOrEqual(cap);
      expect(spanMs(reqrateUrl(1, r, NOW))).toBeLessThanOrEqual(RAW_CAP_MS);
      expect(spanMs(refclockUrl(1, r, NOW))).toBeLessThanOrEqual(RAW_CAP_MS);
      expect(spanMs(matrixUrl(r, NOW))).toBeLessThanOrEqual(RAW_CAP_MS);
    }
  });

  it('raw-only series (req/s, refclock offset, matrix) are cut to the last 7 d and say so', () => {
    expect(rawOnlyWindow('7d', NOW)).toEqual({ fromMs: NOW - 7 * D, toMs: NOW, truncated: false });
    expect(rawOnlyWindow('30d', NOW)).toEqual({ fromMs: NOW - 7 * D, toMs: NOW, truncated: true });
    expect(rawOnlyWindow('1y', NOW).truncated).toBe(true);
    expect(spanMs(reqrateUrl(1, '1h', NOW))).toBe(H);
    expect(q(refclockUrl(1, '24h', NOW)).get('key')).toBe('mbgLtNgNtpRefclockOffset');
    expect(q(refclockUrl(1, '24h', NOW)).get('idx')).toBe('0');
  });

  it('stats: the window ends at the current 64 s epoch start (one cache key per epoch)', () => {
    const u = statsUrl(2, 'offset', 'tdev', '24h', NOW);
    expect(u).toMatch(/^\/api\/v1\/servers\/2\/stats\?/);
    const p = q(u);
    expect(p.get('series')).toBe('offset');
    expect(p.get('stat')).toBe('tdev');
    const to = Date.parse(p.get('to')!);
    expect(to % 64_000).toBe(0);
    expect(NOW - to).toBeLessThan(64_000);
    expect(to - Date.parse(p.get('from')!)).toBe(D);
    expect(statsUrl(2, 'offset', 'tdev', '24h', NOW + 1000)).toBe(u);
  });
});
