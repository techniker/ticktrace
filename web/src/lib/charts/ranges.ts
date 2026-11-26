// Chart time ranges and the endpoint each range reads.
//
// Raw rows up to 24 h, 1 min aggregates up to 30 d, 1 h aggregates beyond
// (raw series keep at least 2 days, agg_1m at least 7 days and by default a
// year, agg_1h by default forever; internal/store/windows.go). Every request
// stays inside the API caps: 7 d for raw endpoints, 31 d for 1 min buckets,
// 3660 d for 1 h buckets. Series that exist only raw (request rate, device
// refclock offset, the correlation matrix) are cut to the last 7 days, and
// the charts say so.

import { REFCLOCK_OFFSET_KEY, type MetricRef } from '../api';

export type RangeKey = '1h' | '24h' | '7d' | '30d' | '1y';

export const RANGES: readonly RangeKey[] = ['1h', '24h', '7d', '30d', '1y'];

const H = 3_600_000;
const D = 24 * H;

export const RANGE_MS: Record<RangeKey, number> = {
  '1h': H,
  '24h': D,
  '7d': 7 * D,
  '30d': 30 * D,
  '1y': 365 * D,
};

/** Human name of a range, e.g. for captions. */
export const RANGE_NAME: Record<RangeKey, string> = {
  '1h': 'last hour',
  '24h': 'last 24 hours',
  '7d': 'last 7 days',
  '30d': 'last 30 days',
  '1y': 'last year',
};

/** The cap of the raw endpoints (samples, comparison, reqrate, metrics, matrix). */
export const RAW_CAP_MS = 7 * D;

/** The scheduling epoch (internal/scheduler): the stats cache is keyed per epoch. */
const EPOCH_MS = 64_000;

export type Source = { kind: 'raw' } | { kind: 'agg'; bucket: '1m' | '1h'; bucketS: number };

export function sourceFor(r: RangeKey): Source {
  const span = RANGE_MS[r];
  if (span <= D) return { kind: 'raw' };
  if (span <= 30 * D) return { kind: 'agg', bucket: '1m', bucketS: 60 };
  return { kind: 'agg', bucket: '1h', bucketS: 3600 };
}

export interface Window {
  fromMs: number;
  toMs: number;
}

export function windowFor(r: RangeKey, nowMs: number): Window {
  return { fromMs: nowMs - RANGE_MS[r], toMs: nowMs };
}

/** The window of a raw-only series: the range, cut to the last 7 days. */
export function rawOnlyWindow(r: RangeKey, nowMs: number): Window & { truncated: boolean } {
  const span = Math.min(RANGE_MS[r], RAW_CAP_MS);
  return { fromMs: nowMs - span, toMs: nowMs, truncated: span < RANGE_MS[r] };
}

function qs(w: Window, extra: Record<string, string> = {}): string {
  const p = new URLSearchParams({
    from: new Date(w.fromMs).toISOString(),
    to: new Date(w.toMs).toISOString(),
    ...extra,
  });
  return p.toString();
}

const base = (id: number) => `/api/v1/servers/${id}`;

export function offsetUrl(id: number, r: RangeKey, nowMs: number): string {
  const src = sourceFor(r);
  const w = windowFor(r, nowMs);
  return src.kind === 'raw' ? `${base(id)}/samples?${qs(w)}` : `${base(id)}/samples/agg?${qs(w, { bucket: src.bucket })}`;
}

/** Δ; the mode is the server's comparison_mode setting, reported back in the response. */
export function comparisonUrl(id: number, r: RangeKey, nowMs: number): string {
  const src = sourceFor(r);
  const w = windowFor(r, nowMs);
  return src.kind === 'raw'
    ? `${base(id)}/comparison?${qs(w)}`
    : `${base(id)}/comparison/agg?${qs(w, { bucket: src.bucket })}`;
}

export function reqrateUrl(id: number, r: RangeKey, nowMs: number): string {
  return `${base(id)}/reqrate?${qs(rawOnlyWindow(r, nowMs))}`;
}

/** The device refclock offset metric (default: the LTNG object; see refclockMetric). */
export function refclockUrl(
  id: number,
  r: RangeKey,
  nowMs: number,
  metric: MetricRef = { key: REFCLOCK_OFFSET_KEY, idx: '0' },
): string {
  return `${base(id)}/snmp/metrics?${qs(rawOnlyWindow(r, nowMs), { key: metric.key, idx: metric.idx })}`;
}

export function matrixUrl(r: RangeKey, nowMs: number): string {
  return `/api/v1/comparison/matrix?${qs(rawOnlyWindow(r, nowMs))}`;
}

export type StatSeries = 'offset' | 'delta_reference' | 'delta_ensemble' | 'snmp_refclock_offset';
export type StatKind = 'oadev' | 'mdev' | 'tdev' | 'mtie';

/**
 * Stability statistic over the range, ending at the start of the current
 * epoch: requests within one epoch share the server's cache entry.
 */
export function statsUrl(id: number, series: StatSeries, stat: StatKind, r: RangeKey, nowMs: number): string {
  const to = Math.floor(nowMs / EPOCH_MS) * EPOCH_MS;
  return `${base(id)}/stats?${qs({ fromMs: to - RANGE_MS[r], toMs: to }, { series, stat })}`;
}
