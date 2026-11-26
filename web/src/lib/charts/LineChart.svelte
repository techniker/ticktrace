<script lang="ts">
  // A single time series without a band (request rate, device refclock
  // offset). Null rows break the line; a joined table (device reading) has
  // none, so its line runs on across missing polls.
  import type uPlot from 'uplot';
  import { formatAxisPlain, plainIncrs } from '../format';
  import Chart from './Chart.svelte';
  import type { ChartTheme } from '../palette';
  import { axisStyle, line, nsAxis, nsScale, plainRange, timeX } from './specs';
  import { tooltipPlugin } from './tooltip';
  import type { Table } from './transform';

  let {
    table,
    name,
    unit,
    format,
    xRange,
    label,
    colour = 0,
    height = 160,
    resolution = 1,
  }: {
    table: Table;
    /** Legend name of the series. */
    name: string;
    /** 'ns': a value axis in ns at 1 ns resolution; otherwise the axis label (e.g. "req/s"). */
    unit: string;
    format: (v: number) => string;
    xRange: [number, number];
    label: string;
    colour?: number;
    height?: number;
    /** The finest meaningful step of the values (ns for 'ns'; e.g. 1/window for rates). */
    resolution?: number;
  } = $props();

  const make = $derived.by(() => {
    const n = name;
    const u = unit;
    const c = colour;
    const f = format;
    const res = resolution;
    return (t: ChartTheme): Omit<uPlot.Options, 'width' | 'height'> => {
      const x = timeX(t);
      const y: uPlot.Axis =
        u === 'ns'
          ? nsAxis(t, 'offset', () => res)
          : {
              ...axisStyle(t),
              label: u,
              labelSize: 18,
              size: 60,
              incrs: () => plainIncrs(res),
              values: (_u, splits, _ai, _space, incr) => formatAxisPlain(splits, incr),
            };
      return {
        scales:
          u === 'ns'
            ? { x: { time: true }, y: nsScale(() => res) }
            : { x: { time: true }, y: { range: (_u, mn, mx) => plainRange(mn, mx, res) } },
        axes: [x.axis, y],
        series: [x.series, line(t, c, n, (_u, v) => (v === null ? '—' : f(v)))],
        cursor: { drag: { x: false, y: false } },
        plugins: [tooltipPlugin({ surface: t.surface })],
      };
    };
  });
</script>

<Chart
  {make}
  data={[table.xs, table.cols[0]] as uPlot.AlignedData}
  {xRange}
  {height}
  gaps={table.gaps}
  points={table.points}
  {label}
/>
