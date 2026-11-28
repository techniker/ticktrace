<script lang="ts">
  // A small chart of a server card with axes (card.ts). data-gaps counts
  // breaks for missing measurements (timing series), data-missing the polls
  // joined over (device readings), data-points the measured points.
  import { untrack } from 'svelte';
  import type uPlot from 'uplot';
  import Chart from './Chart.svelte';
  import type { ChartTheme } from '../palette';
  import { cardSpec, type CardSeries } from './card';

  let {
    series,
    xMin,
    xMax,
    label,
    testid,
    height = 124,
  }: {
    series: CardSeries;
    xMin: number;
    xMax: number;
    label: string;
    testid: string;
    height?: number;
  } = $props();

  let resolution = $derived(series.resolution);
  const kind = $derived(series.kind);
  const make = $derived.by(() => {
    const k = kind;
    const unit = series.unit;
    const labels = series.labels ?? [];
    const threshold = series.threshold;
    return (t: ChartTheme) => cardSpec(k, t, () => untrack(() => resolution), unit, labels, threshold);
  });
</script>

<div
  class="card-chart"
  data-testid={testid}
  data-kind={series.kind}
  data-breaks={series.breaks}
  data-gaps={series.gaps}
  data-missing={series.missing}
  data-points={series.points}
  data-threshold={series.threshold}
>
  <Chart
    {make}
    data={series.data as uPlot.AlignedData}
    xRange={[xMin, xMax]}
    {height}
    gaps={series.gaps}
    points={series.points}
    {label}
  />
</div>

<style>
  .card-chart {
    width: 100%;
    min-width: 0;
  }
</style>
