// Stability statistics (GET /servers/{id}/stats) for log-log charts, their
// labels, and the bounded retry while the server is busy (503 with
// Retry-After when both statistics slots are in use).

import type { BusyOutcome } from '../api';
import { formatCount } from '../format';

export interface StatPoint {
  tau_s: number;
  value: number;
  terms: number;
  ci_lo: number | null;
  ci_hi: number | null;
  edf?: number | null;
}

export interface StatsResponse {
  series: string;
  stat: string;
  domain: string;
  source: string;
  tau0_s: number;
  tau0_original_s: number;
  decimated: boolean;
  n: number;
  gaps: number;
  ci_level: number;
  approximate: boolean;
  interval_inferred: boolean;
  history_sparse: boolean;
  raw_capped: boolean;
  ref_server_id: number | null;
  points: StatPoint[];
}

export interface StabilityData {
  taus: number[];
  values: (number | null)[];
  /** Error bar ends; null where the bar is omitted (missing, or ≤ 0 on a log axis). */
  lo: (number | null)[];
  hi: (number | null)[];
  /** Points that cannot be placed on a log axis (τ or value ≤ 0 or not finite). */
  omitted: number;
}

const pos = (v: number | null | undefined): v is number => typeof v === 'number' && Number.isFinite(v) && v > 0;

/**
 * Columns for log-log axes. A log axis has no place for 0 or negative
 * numbers: such values (and error bars reaching there) are left out, counted
 * in `omitted`, never clamped to a made-up positive value.
 */
export function stabilityData(r: StatsResponse): StabilityData {
  const out: StabilityData = { taus: [], values: [], lo: [], hi: [], omitted: 0 };
  for (const p of r.points) {
    if (!pos(p.tau_s)) {
      out.omitted++;
      continue;
    }
    const ok = pos(p.value);
    if (!ok) out.omitted++;
    const bar = ok && pos(p.ci_lo) && pos(p.ci_hi);
    out.taus.push(p.tau_s);
    out.values.push(ok ? p.value : null);
    out.lo.push(bar ? p.ci_lo : null);
    out.hi.push(bar ? p.ci_hi : null);
  }
  return out;
}

export const SERIES_NAMES: Record<string, string> = {
  offset: 'θ (offset)',
  delta_reference: 'Δ vs reference',
  delta_ensemble: 'Δ vs ensemble',
  snmp_refclock_offset: 'device refclock offset',
};

/** What a loaded response shows, taken from the response itself (never from the current selection). */
export function loadedTitle(r: StatsResponse): string {
  return `${STAT_NAMES[r.stat] ?? r.stat} of ${SERIES_NAMES[r.series] ?? r.series}`;
}

export interface Selection {
  id: number;
  series: string;
  stat: string;
  range: string;
}

/** True when the loaded data no longer matches what is selected (a new request is under way). */
export function isStale(loaded: Selection, selected: Selection): boolean {
  return (
    loaded.id !== selected.id ||
    loaded.series !== selected.series ||
    loaded.stat !== selected.stat ||
    loaded.range !== selected.range
  );
}

export const STAT_NAMES: Record<string, string> = {
  oadev: 'overlapping Allan deviation (OADEV)',
  mdev: 'modified Allan deviation (MDEV)',
  tdev: 'time deviation (TDEV)',
  mtie: 'maximum time interval error (MTIE)',
};

const SOURCES: Record<string, string> = {
  agg_1h: '1 h aggregates (minimum-delay value per hour)',
};

/** The 64 s scheduling epoch (internal/scheduler). */
const EPOCH_S = 64;

/**
 * What the series' values are. Raw monitor values are one minimum-delay
 * sample per epoch, unless the server was probed at a sub-epoch interval:
 * then they are sampled at that interval (τ0 before decimation). Device
 * values are one per SNMP poll.
 */
function sourceLabel(r: StatsResponse): string {
  if (r.source !== 'raw') return SOURCES[r.source] ?? r.source;
  if (r.domain === 'device_internal') return `raw values, one per SNMP poll (${r.tau0_original_s} s)`;
  if (r.tau0_original_s < EPOCH_S) return `raw values sampled every ${r.tau0_original_s} s`;
  return 'raw per-epoch values';
}

/** The facts the statistic rests on, each as a short label. */
export function statsLabels(r: StatsResponse): string[] {
  const l = [
    `N = ${r.n}`,
    // τ0 is an exact grid spacing in seconds; shown as is.
    `τ0 = ${r.tau0_s} s` + (r.decimated ? ` (decimated from ${r.tau0_original_s} s)` : ''),
    `CI ${(r.ci_level * 100).toFixed(1)} %`,
    `source: ${sourceLabel(r)}`,
  ];
  if (r.domain === 'device_internal') l.push('device-internal measurement (not the monitor’s)');
  if (r.approximate) l.push('approximate');
  if (r.interval_inferred) l.push('interval inferred from the data');
  if (r.history_sparse) l.push('history sparse at window start');
  if (r.raw_capped) l.push('raw capped: window too long for raw values');
  return l;
}

/** "12 ns" / "3.4e−11": a statistic value at 2 significant digits. */
export function formatStat(v: number, stat: string): string {
  if (stat === 'tdev' || stat === 'mtie') return formatSeconds(v, 2);
  return v.toExponential(1).replace('-', '−');
}

/** Seconds in ps…s with `sig` significant digits. */
export function formatSeconds(v: number, sig = 2): string {
  const units: [number, string][] = [
    [1, 's'],
    [1e-3, 'ms'],
    [1e-6, 'µs'],
    [1e-9, 'ns'],
    [1e-12, 'ps'],
  ];
  for (const [f, name] of units) {
    if (Math.abs(v) >= f || f === 1e-12) return `${formatCount(v / f, sig)} ${name}`;
  }
  return `${v} s`;
}

export interface RetryOptions {
  /** Retries after the first attempt. */
  maxRetries: number;
  sleep: (ms: number) => Promise<void>;
  /** Called before each wait with the seconds to wait. */
  onBusy?: (retryAfterS: number) => void;
  /** Checked after each wait; a cancelled run returns null. */
  cancelled?: () => boolean;
}

const MAX_WAIT_S = 60;

/**
 * Runs once() until it is not busy, waiting the server's Retry-After (1 to
 * 60 s) between attempts, at most maxRetries times: one request at a time,
 * never a storm. Returns the last outcome (busy when every attempt was), or
 * null when cancelled.
 */
export async function busyRetry<T>(once: () => Promise<BusyOutcome<T>>, o: RetryOptions): Promise<BusyOutcome<T> | null> {
  let r = await once();
  for (let i = 0; i < o.maxRetries && r.busy; i++) {
    const s = Math.min(MAX_WAIT_S, Math.max(1, r.retryAfterS));
    o.onBusy?.(s);
    await o.sleep(s * 1000);
    if (o.cancelled?.()) return null;
    r = await once();
  }
  return r;
}
