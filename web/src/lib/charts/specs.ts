// Shared uPlot option builders: UTC time axis, ns value axis with tick steps
// no finer than the data resolution, line and band series. Gaps: every
// series has spanGaps false, so a null row breaks it (and its band).

import type uPlot from 'uplot';
import { axisIncrs, formatAxisNs, formatTimeTicks, nsAxisRange, utcString } from '../format';
import { overlayDash, withAlpha, type ChartTheme } from '../palette';

/** Axis tick and label font: the page's monospace at the caption size. */
export const AXIS_FONT = "400 11px 'JetBrains Mono', ui-monospace, 'SF Mono', Menlo, Consolas, monospace";

export function axisStyle(t: ChartTheme): Partial<uPlot.Axis> {
  return {
    stroke: t.muted,
    font: AXIS_FONT,
    labelFont: AXIS_FONT,
    grid: { stroke: t.rule, width: 1 },
    ticks: { stroke: t.rule, width: 1 },
  };
}

/** The x axis: time in UTC; the legend shows the full UTC time of the cursor. */
export function timeX(t: ChartTheme): { axis: uPlot.Axis; series: uPlot.Series } {
  return {
    axis: {
      ...axisStyle(t),
      label: 'time (UTC)',
      labelSize: 18,
      size: 48,
      values: (_u, splits, _ai, _space, incr) => formatTimeTicks(splits, incr),
    },
    series: { label: 'time', value: (_u, v) => (v == null ? '—' : utcString(v * 1000)) },
  };
}

/** A value axis in ns; resolution (ns) is the finest tick step allowed. */
export function nsAxis(t: ChartTheme, label: string, resolution: () => number): uPlot.Axis {
  return {
    ...axisStyle(t),
    label,
    labelSize: 18,
    size: 78,
    incrs: () => axisIncrs(resolution()),
    values: (_u, splits, _ai, _space, incr) => formatAxisNs(splits, incr),
  };
}

/** The y scale of an ns axis: wide enough for ticks at the resolution (nsAxisRange). */
export function nsScale(resolution: () => number): uPlot.Scale {
  return { range: (_u, mn, mx) => nsAxisRange(mn, mx, resolution()) };
}

/** A plain value range: the data range, padded, at least four resolution steps wide (so ticks exist). */
export function plainRange(mn: number | null, mx: number | null, r: number): [number, number] {
  if (mn === null || mx === null) return [0, 4 * r];
  let lo = mn - (mx - mn) * 0.05;
  let hi = mx + (mx - mn) * 0.05;
  if (hi - lo < 4 * r) {
    const c = (lo + hi) / 2;
    lo = c - 2 * r;
    hi = c + 2 * r;
  }
  return [lo, hi];
}

type Value = (u: uPlot, v: number | null, si: number, idx: number | null) => string;

/** A line in colour i; with `dashed` (overlays), solid for the first n series and dashed once the colours repeat (overlayDash). */
export function line(
  t: ChartTheme,
  i: number,
  label: string,
  value: Value,
  dashed = false,
  extra: Partial<uPlot.Series> = {},
): uPlot.Series {
  const c = t.series[i % t.series.length];
  return {
    label,
    stroke: c,
    width: 1.5,
    dash: dashed ? overlayDash(i, t.series.length) : [],
    spanGaps: false,
    value: (u, v, si, idx) => value(u, v as number | null, si, idx ?? null),
    ...extra,
  };
}

/** A band edge: a faint line without points; its legend row is usually hidden. */
export function edge(t: ChartTheme, i: number, label: string, value?: Value, show = true): uPlot.Series {
  const c = t.series[i % t.series.length];
  return {
    label,
    // A hidden edge is left out of the y auto-range too.
    show,
    stroke: withAlpha(c, 0.45),
    width: 1,
    spanGaps: false,
    points: { show: false },
    value: value ? (u, v, si, idx) => value(u, v as number | null, si, idx ?? null) : () => '',
  };
}

export function bandFill(t: ChartTheme, i: number, hi: number, lo: number, alpha = 0.22): uPlot.Band {
  return { series: [hi, lo], fill: withAlpha(t.series[i % t.series.length], alpha) };
}
