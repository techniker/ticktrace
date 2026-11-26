<script lang="ts">
  // θ or Δ with its band, for one or several series (groups) on one time
  // axis. Raw: the value per measurement, shaded ± u. Aggregated: the
  // minimum-delay value per bucket as the line, shaded min–max per bucket
  // (the spread of the values, not an uncertainty). Gap rows are null in the
  // line and both band edges, so line and band break together.
  import { untrack } from 'svelte';
  import type uPlot from 'uplot';
  import { formatRange, formatUncertain, resolutionFor } from '../format';
  import Chart from './Chart.svelte';
  import type { ChartTheme } from '../palette';
  import { bandFill, edge, line, nsAxis, nsScale, timeX } from './specs';
  import { tooltipPlugin, type TipEntry } from './tooltip';
  import { bandData, medianPositive, type BandGroup } from './transform';

  let {
    groups,
    sym,
    bucketName = null,
    xRange,
    label,
    height = 220,
    single = true,
    showBands = true,
  }: {
    groups: BandGroup[];
    /** The quantity: θ or Δ. */
    sym: string;
    /** "1 min" / "1 h" for aggregated data. */
    bucketName?: string | null;
    xRange: [number, number];
    label: string;
    height?: number;
    /** One series: legend rows without the series name. */
    single?: boolean;
    /**
     * Draw the bands (± u, or min–max). Off, the band edges are hidden and the
     * y scale fits the lines alone, so small differences between several
     * series stay readable when their u is much larger.
     */
    showBands?: boolean;
  } = $props();

  const bd = $derived(bandData(groups));
  const key = $derived(groups.map((g) => `${g.label}\u0000${g.kind}`).join('\u0001') + `|${sym}|${bucketName}|${single}|${showBands}`);

  const at = (col: (number | null | undefined)[] | undefined, idx: number | null) =>
    idx === null || !col ? null : (col[idx] ?? null);

  function spec(t: ChartTheme, gs: { label: string; kind: 'raw' | 'agg' }[], withBands: boolean): Omit<uPlot.Options, 'width' | 'height'> {
    const x = timeX(t);
    const series: uPlot.Series[] = [x.series];
    const bands: uPlot.Band[] = [];
    const tips: TipEntry[] = [];
    /** Line index → its band edges, so hiding a line (legend click) hides its band too. */
    const edges = new Map<number, number[]>();
    gs.forEach((g, i) => {
      const name = single ? '' : `${g.label}: `;
      const c = 1 + 3 * i;
      const centre = (_u: uPlot, v: number | null, _si: number, idx: number | null) => {
        // Overlay without the cursor: no value, so the legend stays a list of names.
        if (!single && idx === null) return '';
        const uu = at(bd.u[i], idx);
        return v === null || uu === null ? '—' : formatUncertain(v, uu).text;
      };
      // Overlay: the legend row is the server (its value is Δ ± u, as the
      // caption says) and the line carries small points, so several lines
      // and their bands stay apart.
      const dots: Partial<uPlot.Series> = single ? {} : { points: { size: 3, width: 1 } };
      if (g.kind === 'raw') {
        series.push(line(t, i, single ? `${sym} ± u` : g.label, centre, !single, dots));
        series.push(edge(t, i, `${name}${sym} − u`, undefined, withBands), edge(t, i, `${name}${sym} + u`, undefined, withBands));
      } else {
        series.push(line(t, i, single ? `${sym} of the minimum-delay sample ± its u` : g.label, centre, !single, dots));
        series.push(edge(t, i, `${name}min`, undefined, withBands));
        series.push(
          edge(t, i, `${name}${sym} min–max per ${bucketName}`, (u, v, _si, idx) => {
            const lo = at(u.data[c + 1] as (number | null)[], idx);
            const uMin = at(bd.u[i], idx);
            // The bucket only carries its smallest u; the range is shown at
            // the coarser of that and the window's typical u.
            const uu = uMin === null ? null : Math.max(uMin, medianPositive(bd.u[i]));
            if (!single && idx === null) return '';
            return v === null || lo === null || uu === null ? '—' : formatRange(lo, v, uu);
          }, withBands),
        );
      }
      edges.set(c, [c + 1, c + 2]);
      tips.push({
        label: single ? (g.kind === 'raw' ? `${sym} ± u` : `${sym} ± u (minimum delay)`) : g.label,
        parts: g.kind === 'raw' ? [{ series: c }] : [{ series: c }, { series: c + 2, prefix: 'min–max' }],
      });
      // Overlaid bands are faint (their edges mark them), so where they
      // overlap the lines stay the focus.
      if (withBands) bands.push(bandFill(t, i, c + 2, c + 1, single ? 0.25 : 0.06));
    });
    return {
      scales: { x: { time: true }, y: nsScale(() => resolutionNs) },
      axes: [x.axis, nsAxis(t, sym === 'Δ' ? 'Δ' : 'θ (offset)', () => resolutionNs)],
      series,
      bands,
      cursor: { drag: { x: false, y: false } },
      legend: { live: true },
      plugins: [tooltipPlugin({ entries: tips, surface: t.surface })],
      hooks: {
        setSeries: [
          (u, si, o) => {
            const es = si === null ? undefined : edges.get(si);
            if (!es || o.show == null) return;
            const show = o.show && withBands;
            for (const e of es) if (u.series[e].show !== show) u.setSeries(e, { show });
          },
        ],
      },
    };
  }

  const make = $derived.by(() => {
    void key;
    const gs = untrack(() => groups.map((g) => ({ label: g.label, kind: g.kind })));
    const withBands = untrack(() => showBands);
    return (t: ChartTheme) => spec(t, gs, withBands);
  });

  const hide = $derived.by(() => {
    void key;
    return untrack(() => groups.flatMap((g, i) => (g.kind === 'raw' ? [2 + 3 * i, 3 + 3 * i] : [2 + 3 * i])));
  });

  /** The finest tick step: the resolution of the typical u (two significant digits). */
  const resolutionNs = $derived(resolutionFor(medianPositive(bd.u.flat())));
</script>

<Chart {make} data={bd.data as uPlot.AlignedData} {xRange} hideLegend={hide} {height} gaps={bd.gaps} points={bd.points} {label} />
