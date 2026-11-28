// API rows to chart columns. x is Unix seconds; y values are ns (rates in
// req/s). Every table goes through breakGapsCols (series.ts): where the
// spacing shows a missing measurement, one row is inserted that is null in
// every column, so lines and bands break there and a gap is never bridged.
// Rows the API itself marks as gaps (Δ without a value) stay null as well.
// That holds for timing series (θ, Δ). Device
// readings (request rate) are joined instead: a missed poll of a slowly
// varying gauge is not a measurement gap, so the line runs from one real
// sample to the next; no point is invented and the missed polls are counted.

import type { AggPoint, ComparePoint, Sample } from '../api';
import { breakGapsCols, cadenceS } from '../series';

export interface Table {
  xs: number[];
  cols: (number | null)[][];
  /** Breaks inserted for missing measurements. */
  gaps: number;
  /** Measured rows with a value. */
  points: number;
  /** Per row, the uncertainty (ns) that sets the shown resolution; null on gap rows. */
  u: (number | null)[];
  /** Joined tables only: polls missing between the rows (by the cadence). */
  missing?: number;
}

/** Polls missing between ascending xs: per step above 1.5 cadences, round(step / cadence) − 1 (at least 1). */
export function missingPolls(xs: readonly number[], cadence: number): number {
  if (!(cadence > 0) || !Number.isFinite(cadence)) return 0;
  let n = 0;
  for (let i = 1; i < xs.length; i++) {
    const d = xs[i] - xs[i - 1];
    if (d > 1.5 * cadence) n += Math.max(1, Math.round(d / cadence) - 1);
  }
  return n;
}

const S = 1_000_000_000n;

/** Decimal-string Unix ns to Unix seconds (exact to the µs, plenty for a chart). */
export function nsToS(tNs: string): number {
  const v = BigInt(tNs);
  return Number(v / S) + Number(v % S) / 1e9;
}

function byT<T>(rows: readonly T[], key: (r: T) => string): T[] {
  return rows
    .map((r) => ({ r, t: BigInt(key(r)) }))
    .sort((a, b) => (a.t < b.t ? -1 : a.t > b.t ? 1 : 0))
    .map((x) => x.r);
}

/** Builds a table from sorted rows; the u column rides along so markers line up. */
function table(xs: number[], cols: (number | null)[][], u: (number | null)[], maxStep: number): Table {
  const g = breakGapsCols(xs, [...cols, u], maxStep);
  const out = g.cols.slice(0, cols.length);
  return {
    xs: g.xs,
    cols: out,
    gaps: g.gaps,
    points: cols.length > 0 ? cols[0].filter((v) => v !== null).length : 0,
    u: g.cols[cols.length],
  };
}

/** Raw θ: columns [θ, θ − u, θ + u] with u = δ/2 per sample. */
export function rawOffsetTable(samples: readonly Sample[], intervalS: number): Table {
  const rows = byT(samples, (s) => s.t_ns);
  const xs = rows.map((s) => nsToS(s.t_ns));
  const step = gapStepS(cadenceS(xs, intervalS));
  return table(
    xs,
    [
      rows.map((s) => s.offset_ns),
      rows.map((s) => s.offset_ns - s.uncertainty_ns),
      rows.map((s) => s.offset_ns + s.uncertainty_ns),
    ],
    rows.map((s) => s.uncertainty_ns),
    step,
  );
}

/** Raw Δ: columns [Δ, Δ − u, Δ + u]; a point without Δ stays a null row. */
export function rawDeltaTable(points: readonly ComparePoint[], intervalS: number): Table {
  const rows = byT(points, (p) => p.t_ns);
  const xs = rows.map((p) => nsToS(p.t_ns));
  const step = 1.5 * cadenceS(xs, comparisonCadenceS(intervalS));
  const ok = (p: ComparePoint) => p.delta_ns !== null && p.u_ns !== null;
  return table(
    xs,
    [
      rows.map((p) => (ok(p) ? p.delta_ns : null)),
      rows.map((p) => (ok(p) ? p.delta_ns! - p.u_ns! : null)),
      rows.map((p) => (ok(p) ? p.delta_ns! + p.u_ns! : null)),
    ],
    rows.map((p) => (ok(p) ? p.u_ns : null)),
    step,
  );
}

/**
 * Aggregate buckets: columns [min, max, minimum-delay value]. Buckets are
 * plotted at their start. Probes every intervalS seconds can leave a bucket
 * shorter than the interval empty, so consecutive occupied buckets are up to
 * bucketS + intervalS apart without anything missing; only a larger step is
 * a gap. u per bucket: δmin/2 of the minimum-delay sample for offsets; for
 * Δ buckets the API's min_delay_ns already is the minimum u.
 */
export function aggTable(rows: readonly AggPoint[], bucketS: number, intervalS: number, kind: 'offset' | 'delta'): Table {
  const sorted = byT(rows, (r) => r.bucket_ns);
  return table(
    sorted.map((r) => nsToS(r.bucket_ns)),
    [sorted.map((r) => r.min_ns), sorted.map((r) => r.max_ns), sorted.map((r) => r.min_delay_offset_ns)],
    sorted.map((r) => (kind === 'offset' ? r.min_delay_ns / 2 : r.min_delay_ns)),
    bucketS + (kind === 'delta' ? comparisonCadenceS(intervalS) : intervalS),
  );
}

/**
 * Spacing of comparison rows: one per 64 s epoch, or per probe cycle above
 * it. A server probed faster than the epoch still has one Δ per epoch, so its
 * probe interval must not set the gap threshold.
 */
export function comparisonCadenceS(intervalS: number): number {
  return Math.max(intervalS, EPOCH_S);
}

/**
 * Largest spacing of θ samples that still counts as consecutive. A sample is
 * stamped with the time of its burst's minimum-delay request, so below one
 * epoch (bursts of 3–4 requests within a few seconds) neighbours can be up to
 * twice the interval apart without a probe missing; at an epoch or more the
 * burst spread is small against the interval and 1.5× applies (internal/graph
 * gapStep).
 */
export function gapStepS(cadence: number): number {
  return cadence < EPOCH_S ? 2 * cadence : 1.5 * cadence;
}

/** The comparison epoch (s). */
export const EPOCH_S = 64;

/**
 * Comparison rows per reference server, in order of first appearance. After
 * a reference change a bucket can exist once per reference; they are never
 * merged into one line.
 */
export function splitByRef<T extends { ref_server_id: number | null }>(rows: readonly T[]): Map<number | null, T[]> {
  const m = new Map<number | null, T[]>();
  for (const r of rows) {
    const k = r.ref_server_id;
    if (!m.has(k)) m.set(k, []);
    m.get(k)!.push(r);
  }
  return m;
}

export interface Aligned {
  xs: number[];
  /** null: the series' own gap (breaks the line); undefined: no row of that series at this x. */
  cols: (number | null | undefined)[][];
}

/**
 * Puts several tables on one x axis (the union of their xs). At the x of
 * other series a series has no row and gets undefined, which uPlot steps
 * over (drawing straight on). Its own null rows (gaps) are null-expanded:
 * the null spreads over the adjacent runs of undefined on both sides, so
 * the gap runs from its last point before the outage to its first point
 * after it. Without that, uPlot's gap clip would only cover the pixels next
 * to the null row and the line (and its band) would be drawn across the
 * outage wherever another series has points (uPlot.join's NULL_EXPAND).
 */
export function alignTables(tables: readonly { xs: readonly number[]; cols: readonly (readonly (number | null)[])[] }[]): Aligned {
  const xs = [...new Set(tables.flatMap((t) => t.xs))].sort((a, b) => a - b);
  const pos = new Map(xs.map((x, i) => [x, i]));
  const cols: (number | null | undefined)[][] = [];
  for (const t of tables) {
    for (const c of t.cols) {
      const col: (number | null | undefined)[] = new Array(xs.length).fill(undefined);
      t.xs.forEach((x, i) => (col[pos.get(x)!] = c[i]));
      cols.push(nullExpand(col));
    }
  }
  return { xs, cols };
}

/** Spreads every null over the runs of undefined right before and after it. */
export function nullExpand(col: (number | null | undefined)[]): (number | null | undefined)[] {
  const out = col.slice();
  for (let i = 0; i < col.length; i++) {
    if (col[i] !== null) continue;
    for (let j = i - 1; j >= 0 && out[j] === undefined; j--) out[j] = null;
    for (let j = i + 1; j < col.length && out[j] === undefined; j++) out[j] = null;
  }
  return out;
}

/**
 * Request rates (req/s), each averaged over its own window. A device
 * reading, so missing polls are joined (no null rows, gaps 0) and counted
 * in `missing`.
 */
export function rateTable(rates: readonly { t_ns: string; rate: number; window_s: number }[]): Table {
  const rows = byT(rates, (r) => r.t_ns).filter((r) => Number.isFinite(r.rate));
  const xs = rows.map((r) => nsToS(r.t_ns));
  return {
    xs,
    cols: [rows.map((r) => r.rate)],
    gaps: 0,
    points: rows.length,
    u: rows.map(() => null),
    missing: missingPolls(xs, cadenceS(xs, Infinity)),
  };
}

/**
 * Device refclock offsets (exact int ns). The device's own reading, not a
 * measurement of this monitor, so like the other device readings missing
 * polls are joined (no null rows, gaps 0) and counted in `missing`.
 */
export function refclockTable(points: readonly { t_ns: string; ns: number }[]): Table {
  const rows = byT(points, (p) => p.t_ns).filter((p) => Number.isFinite(p.ns));
  const xs = rows.map((p) => nsToS(p.t_ns));
  return {
    xs,
    cols: [rows.map((p) => p.ns)],
    gaps: 0,
    points: rows.length,
    u: rows.map(() => 1),
    missing: missingPolls(xs, cadenceS(xs, Infinity)),
  };
}

export interface BandGroup {
  label: string;
  table: Table;
  /** raw: cols [value, value − u, value + u]; agg: cols [min, max, minimum-delay value]. */
  kind: 'raw' | 'agg';
}

export interface BandData {
  /** [xs, then per group: centre line, lower edge, upper edge]. */
  data: (number | null | undefined)[][];
  /** Per group, the aligned u column (resolution of each row). */
  u: (number | null | undefined)[][];
  gaps: number;
  points: number;
}

/** Puts band groups on one x axis in the plotted column order (centre, low, high). */
export function bandData(groups: readonly BandGroup[]): BandData {
  const a = alignTables(
    groups.map((g) => {
      const [c0, c1, c2] = g.table.cols;
      const cols = g.kind === 'raw' ? [c0, c1, c2] : [c2, c0, c1];
      return { xs: g.table.xs, cols: [...cols, g.table.u] };
    }),
  );
  const data: (number | null | undefined)[][] = [a.xs];
  const u: (number | null | undefined)[][] = [];
  groups.forEach((_, g) => {
    data.push(a.cols[4 * g], a.cols[4 * g + 1], a.cols[4 * g + 2]);
    u.push(a.cols[4 * g + 3]);
  });
  return {
    data,
    u,
    gaps: groups.reduce((s, g) => s + g.table.gaps, 0),
    points: groups.reduce((s, g) => s + g.table.points, 0),
  };
}

/** The median of the positive values (the typical resolution source); 1 when there is none. */
export function medianPositive(vs: readonly (number | null | undefined)[]): number {
  const p = vs.filter((v): v is number => typeof v === 'number' && v > 0).sort((a, b) => a - b);
  if (p.length === 0) return 1;
  return p[Math.floor(p.length / 2)];
}
