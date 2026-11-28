<script lang="ts">
  // Offset history θ of one server over the selected range.
  import { untrack } from 'svelte';
  import { getJSON, type AggPoint, type Sample, type ServerInfo } from '../api';
  import BandChart from './BandChart.svelte';
  import ChartBox from './ChartBox.svelte';
  import { bucketName } from './delta';
  import { Loader, refreshMs } from './loader.svelte';
  import { RANGE_NAME, offsetUrl, sourceFor, windowFor, type RangeKey, type Source } from './ranges';
  import { aggTable, rawOffsetTable, type BandGroup } from './transform';

  let { server, range }: { server: ServerInfo; range: RangeKey } = $props();

  interface Loaded {
    range: RangeKey;
    source: Source;
    group: BandGroup;
    xRange: [number, number];
  }

  const loader = new Loader<Loaded>();

  async function fetchOnce(s: ServerInfo, r: RangeKey): Promise<Loaded> {
    const now = Date.now();
    const src = sourceFor(r);
    const w = windowFor(r, now);
    const url = offsetUrl(s.id, r, now);
    const table =
      src.kind === 'raw'
        ? rawOffsetTable(await getJSON<Sample[]>(url), s.interval_s)
        : aggTable(await getJSON<AggPoint[]>(url), src.bucketS, s.interval_s, 'offset');
    return {
      range: r,
      source: src,
      group: { label: s.label, table, kind: src.kind },
      xRange: [w.fromMs / 1000, w.toMs / 1000],
    };
  }

  $effect(() => {
    const s = server;
    const r = range;
    untrack(() => void loader.run(() => fetchOnce(s, r)));
    const t = setInterval(() => void loader.run(() => fetchOnce(s, r)), refreshMs(r));
    return () => {
      clearInterval(t);
      loader.cancel();
    };
  });

  const v = $derived(loader.value);
  const bucket = $derived(v ? bucketName(v.source) : null);
</script>

<ChartBox
  testid="chart-offset"
  title="Offset θ"
  subject={server.label}
  meta={v ? `${v.group.table.points} ${v.source.kind === 'raw' ? 'samples' : 'buckets'} · ${v.range}` : undefined}
  loading={loader.loading}
  error={loader.error}
  empty={v !== null && v.group.table.points === 0}
>
  {#if v}
    <BandChart
      groups={[v.group]}
      sym="θ"
      bucketName={bucket}
      xRange={v.xRange}
      label="Offset θ of {server.label}, {RANGE_NAME[v.range]}"
    />
  {/if}
  {#snippet caption()}
    {#if v}
      {#if v.source.kind === 'raw'}
        Line: θ of each probe (raw samples). Shaded: θ ± u, u = δ/2 per sample.
      {:else}
        Line: θ of the minimum-delay sample per {bucket}. Shaded: θ min–max per {bucket} — the spread of θ in the
        bucket, not uncertainty. Time = bucket start.
      {/if}
      {v.group.table.points}
      {v.source.kind === 'raw' ? 'samples' : 'buckets'}. {RANGE_NAME[v.range]}.
    {/if}
  {/snippet}
</ChartBox>
