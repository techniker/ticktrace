// The small charts of a server card: θ with its ± u band, request rate,
// device refclock offset. Each has a y axis with ticks in its unit (ns
// values auto-scaled, never finer than the data resolution), a UTC time
// axis with HH:MM ticks and a light grid. Gap rule by kind: θ is a timing
// series and breaks where measurements are missing; the request rate and
// the refclock offset are device readings and are joined across missing
// polls (transform.ts).

import type uPlot from 'uplot';
import type { Sample } from '../api';
import { formatAxisNs, formatAxisPlain, formatTimeTicks, plainIncrs, axisIncrs, resolutionFor } from '../format';
import type { ChartTheme } from '../palette';
import { axisStyle, bandFill, edge, line, nsScale, plainRange } from './specs';
import { medianPositive, rateTable, rawOffsetTable, refclockTable } from './transform';

export type CardKind = 'theta' | 'rate' | 'refclock';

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
export function cardSpec(kind: CardKind, t: ChartTheme, resolution: () => number): Omit<uPlot.Options, 'width' | 'height'> {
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
  const yAxis: uPlot.Axis =
    kind === 'rate'
      ? {
          ...yBase,
          label: 'req/s',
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
  const none = () => '';
  const series: uPlot.Series[] = [{}];
  const bands: uPlot.Band[] = [];
  if (kind === 'theta') {
    series.push(line(t, 0, 'θ', none, false, { width: 1.25, points: { show: false } }));
    series.push(edge(t, 0, 'θ − u'), edge(t, 0, 'θ + u'));
    bands.push(bandFill(t, 0, 3, 2, 0.25));
  } else {
    // spanGaps: device readings (rate, refclock offset) have no null rows
    // (joined in transform.ts).
    series.push(
      line(t, kind === 'rate' ? 1 : 2, kind === 'rate' ? 'req/s' : 'refclock offset', none, false, {
        width: 1.25,
        points: { show: false },
        spanGaps: true,
      }),
    );
  }
  return {
    padding: [6, 24, 0, 0],
    scales: {
      x: { time: true },
      y: kind === 'rate' ? { range: (_u, mn, mx) => plainRange(mn, mx, resolution()) } : nsScale(resolution),
    },
    axes: [xAxis, yAxis],
    series,
    bands,
    legend: { show: false },
    cursor: { show: false },
    select: { show: false, left: 0, top: 0, width: 0, height: 0 },
  };
}
