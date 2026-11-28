// The small charts of a server card: θ with its ± u band, request rate,
// device refclock offset. Each has a y axis with ticks in its unit (ns
// values auto-scaled, never finer than the data resolution), a UTC time
// axis with HH:MM ticks and a light grid. Gap rule by kind: θ is a timing
// series and breaks where measurements are missing; the request rate and
// the refclock offset are device readings and are joined across missing
// polls (transform.ts).

import type uPlot from 'uplot';
import type { ApiSeries, Sample } from '../api';
import { formatAxisNs, formatAxisPlain, formatCount, formatSig, formatTimeTicks, plainIncrs, axisIncrs, resolutionFor } from '../format';
import type { ChartTheme } from '../palette';
import { axisStyle, bandFill, edge, line, nsScale, plainRange, timeX } from './specs';
import { tooltipPlugin, type TipEntry } from './tooltip';
import { medianPositive, nsToS, rateTable, rawOffsetTable, refclockTable } from './transform';

/** plain: device API readings, one or more lines in one unit (antenna temperature, satellites, C/N0). */
export type CardKind = 'theta' | 'rate' | 'refclock' | 'plain';

export interface CardSeries {
  kind: CardKind;
  /** theta: [xs, θ, θ − u, θ + u]; otherwise [xs, value]. */
  data: (number | null)[][];
  /** Breaks inserted for missing measurements (timing series only). */
  gaps: number;
  /** Polls joined over (device readings only). */
  missing: number;
  points: number;
  /** Finest meaningful tick step (ns for θ and refclock, req/s for rate). */
  resolution: number;
  /** Whether missing points break the line (false: joined). */
  breaks: boolean;
  /** plain: the unit on the y axis and the name of each line. */
  unit?: string;
  labels?: string[];
  /** plain: a dashed reference line at this value (kept inside the y range). */
  threshold?: number;
}

/**
 * Device API readings (plain kind): the series on one time axis (the union
 * of their times; a series without a value at a time has null there and
 * its line is joined across, as for every device reading).
 */
export function apiCardSeries(
  series: readonly ApiSeries[],
  unit: string,
  resolution: number,
  label: (idx: string) => string,
): CardSeries {
  const times = [...new Set(series.flatMap((s) => s.points.map((p) => p.t_ns)))].sort((a, b) =>
    a.length !== b.length ? a.length - b.length : a < b ? -1 : a > b ? 1 : 0,
  );
  const at = new Map(times.map((t, i) => [t, i]));
  const cols = series.map((s) => {
    const col: (number | null)[] = times.map(() => null);
    for (const p of s.points) if (Number.isFinite(p.v)) col[at.get(p.t_ns)!] = p.v;
    return col;
  });
  const xs = times.map(nsToS);
  return {
    kind: 'plain',
    data: [xs, ...cols],
    gaps: 0,
    missing: 0,
    points: times.length,
    resolution,
    breaks: false,
    unit,
    labels: series.map((s) => label(s.idx)),
  };
}

/** θ per sample with u = δ/2; the tick step follows the typical u. */
export function thetaSeries(samples: readonly Sample[], intervalS: number): CardSeries {
  const t = rawOffsetTable(samples, intervalS);
  return {
    kind: 'theta',
    data: [t.xs, ...t.cols],
    gaps: t.gaps,
    missing: 0,
    points: t.points,
    resolution: resolutionFor(medianPositive(t.u)),
    breaks: true,
  };
}

/** Request rates; resolution 1 / averaging window (one request per window). */
export function rateSeries(
  rates: readonly { t_ns: string; rate: number; window_s: number }[],
  averageOverS: number | null,
): CardSeries {
  const t = rateTable(rates);
  return {
    kind: 'rate',
    data: [t.xs, t.cols[0]],
    gaps: 0,
    missing: t.missing ?? 0,
    points: t.points,
    resolution: averageOverS !== null && averageOverS > 0 ? 1 / averageOverS : 1,
    breaks: false,
  };
}

/** Device refclock offsets (exact integer ns). */
export function refclockSeries(points: readonly { t_ns: string; ns: number }[]): CardSeries {
  const t = refclockTable(points);
  return {
    kind: 'refclock',
    data: [t.xs, t.cols[0]],
    gaps: t.gaps,
    missing: 0,
    points: t.points,
    resolution: 1,
    breaks: false,
  };
}

const FONT = "11px 'JetBrains Mono', ui-monospace, 'SF Mono', Menlo, Consolas, monospace";

/** HH:MM in UTC (the caption says UTC; the date is the last hour's). */
export function cardTimeTicks(splits: readonly number[], incrS: number): string[] {
  return formatTimeTicks(splits, Math.max(60, incrS)).map((s) => s.split('\n')[0]);
}

/** uPlot options of a card chart. resolution is read when the axis is laid out. */
export function cardSpec(
  kind: CardKind,
  t: ChartTheme,
  resolution: () => number,
  unit?: string,
  labels: readonly string[] = [],
  threshold?: number,
): Omit<uPlot.Options, 'width' | 'height'> {
  const xAxis: uPlot.Axis = {
    ...axisStyle(t),
    font: FONT,
    size: 24,
    gap: 3,
    space: 56,
    ticks: { stroke: t.rule, width: 1, size: 3 },
    values: (_u, splits, _ai, _space, incr) => cardTimeTicks(splits, incr),
  };
  const yBase: uPlot.Axis = {
    ...axisStyle(t),
    font: FONT,
    gap: 3,
    space: 22,
    ticks: { stroke: t.rule, width: 1, size: 3 },
  };
  const plain = kind === 'rate' || kind === 'plain';
  const yAxis: uPlot.Axis =
    plain
      ? {
          ...yBase,
          label: kind === 'rate' ? 'req/s' : (unit ?? ''),
          labelFont: FONT,
          labelSize: 14,
          labelGap: 0,
          size: 44,
          incrs: () => plainIncrs(resolution()),
          values: (_u, splits, _ai, _space, incr) => formatAxisPlain(splits, incr),
        }
      : {
          ...yBase,
          size: 64,
          incrs: () => axisIncrs(resolution()),
          values: (_u, splits, _ai, _space, incr) => formatAxisNs(splits, incr),
        };
  // Values at the cursor (tooltip and legend).
  const ns = (_u: uPlot, v: number | null) => (v === null ? '—' : formatSig(v));
  const count = (suffix: string) => (_u: uPlot, v: number | null) =>
    v === null ? '—' : suffix ? `${formatCount(v)} ${suffix}` : formatCount(v);
  const series: uPlot.Series[] = [timeX(t).series];
  const bands: uPlot.Band[] = [];
  let tips: TipEntry[] | undefined;
  if (kind === 'theta') {
    series.push(line(t, 0, 'θ', ns, false, { width: 1.25, points: { show: false } }));
    series.push(edge(t, 0, 'θ − u', ns), edge(t, 0, 'θ + u', ns));
    bands.push(bandFill(t, 0, 3, 2, 0.25));
    tips = [{ label: 'θ', parts: [{ series: 1 }, { series: 2, prefix: 'from' }, { series: 3, prefix: 'to' }] }];
  } else if (kind === 'plain') {
    // Device readings: joined across missing polls.
    labels.forEach((l, i) =>
      series.push(line(t, i, l, count(unit ?? ''), false, { width: 1.25, points: { show: false }, spanGaps: true })),
    );
  } else {
    // spanGaps: device readings (rate, refclock offset) have no null rows
    // (joined in transform.ts).
    series.push(
      line(t, kind === 'rate' ? 1 : 2, kind === 'rate' ? 'req/s' : 'refclock offset', kind === 'rate' ? count('req/s') : ns, false, {
        width: 1.25,
        points: { show: false },
        spanGaps: true,
      }),
    );
  }
  const withThreshold = (mn: number | null, mx: number | null): [number | null, number | null] =>
    threshold === undefined || mn === null || mx === null
      ? [mn, mx]
      : [Math.min(mn, threshold - resolution()), Math.max(mx, threshold + resolution())];
  const plugins = [tooltipPlugin({ entries: tips, surface: t.surface })];
  if (threshold !== undefined) plugins.push(thresholdPlugin(threshold, t.muted));
  return {
    padding: [6, 24, 0, 0],
    scales: {
      x: { time: true },
      y: plain ? { range: (_u, mn, mx) => plainRange(...withThreshold(mn, mx), resolution()) } : nsScale(resolution),
    },
    axes: [xAxis, yAxis],
    series,
    bands,
    // A plain chart with several lines names them below the plot.
    legend: { show: kind === 'plain' && labels.length > 1 },
    // A vertical cursor with the values of every line at that time.
    cursor: { drag: { x: false, y: false } },
    plugins,
    select: { show: false, left: 0, top: 0, width: 0, height: 0 },
  };
}

/** A dashed horizontal reference line at value, drawn under the series. */
export function thresholdPlugin(value: number, colour: string): uPlot.Plugin {
  return {
    hooks: {
      drawAxes: (u: uPlot) => {
        const y = u.valToPos(value, 'y', true);
        const { left, top, width, height } = u.bbox;
        if (!Number.isFinite(y) || y < top || y > top + height) return;
        const ctx = u.ctx;
        ctx.save();
        ctx.strokeStyle = colour;
        ctx.lineWidth = Math.max(1, devicePixelRatio || 1);
        ctx.setLineDash([6 * (devicePixelRatio || 1), 4 * (devicePixelRatio || 1)]);
        ctx.beginPath();
        ctx.moveTo(left, y);
        ctx.lineTo(left + width, y);
        ctx.stroke();
        ctx.restore();
      },
    },
  };
}
