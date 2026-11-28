<script lang="ts">
  // Δ of one server against the comparison base (reference server or
  // ensemble median, as the API reports it) over the selected range.
  import { untrack } from 'svelte';
  import type { ServerInfo } from '../api';
  import BandChart from './BandChart.svelte';
  import ChartBox from './ChartBox.svelte';
  import { bucketName, loadDelta, type DeltaLoaded } from './delta';
  import { Loader, refreshMs } from './loader.svelte';
  import { RANGE_NAME, type RangeKey } from './ranges';

  let { server, servers, range }: { server: ServerInfo; servers: ServerInfo[]; range: RangeKey } = $props();

  const loader = new Loader<DeltaLoaded>();

  $effect(() => {
    const s = server;
    const r = range;
    const all = untrack(() => servers);
    untrack(() => void loader.run(() => loadDelta(s, r, all)));
    const t = setInterval(() => void loader.run(() => loadDelta(s, r, all)), refreshMs(r));
    return () => {
      clearInterval(t);
      loader.cancel();
    };
  });

  const v = $derived(loader.value);
  const bucket = $derived(v ? bucketName(v.source) : null);
  const isRef = $derived(v !== null && v.mode === 'reference' && server.is_reference);
  const points = $derived(v ? v.groups.reduce((n, g) => n + g.table.points, 0) : 0);
</script>

<ChartBox
  testid="chart-delta"
  title="Δ"
  subject={server.label}
  meta={v && !isRef ? `${points} ${v.source.kind === 'raw' ? 'values' : 'buckets'} · ${v.range}` : undefined}
  loading={loader.loading}
  error={loader.error}
  empty={v !== null && !isRef && points === 0}
>
  {#if isRef}
    <p class="muted small ref-note">No Δ: this is the reference server, the base of the comparison.</p>
  {:else if v && points > 0}
    <BandChart
      groups={v.groups}
      sym="Δ"
      bucketName={bucket}
      xRange={v.xRange}
      single={v.groups.length === 1}
      label="Δ of {server.label} vs {v.label}, {RANGE_NAME[v.range]}"
    />
  {/if}
  {#snippet caption()}
    {#if v && !isRef}
      Δ = θ − θ of the base; base: {v.label}.
      {#if v.source.kind === 'raw'}
        Line: Δ per epoch. Shaded: Δ ± u of the comparison.
      {:else}
        Line: Δ with the smallest u per {bucket}. Shaded: Δ min–max per {bucket} — the spread of Δ in the bucket, not
        uncertainty. Time = bucket start.
      {/if}
      {points}
      {v.source.kind === 'raw' ? 'values' : 'buckets'}.
      {RANGE_NAME[v.range]}.
      {#if v.note}<br />Note: {v.note}{/if}
    {/if}
  {/snippet}
</ChartBox>

<style>
  .muted {
    color: var(--text-muted);
  }
  .small {
    font-size: var(--fs-sm);
  }
  .ref-note {
    margin: var(--sp-2) 0;
  }
</style>
