<script lang="ts">
  // NTP requests per second served by a Meinberg device (SNMP counter
  // deltas), each value averaged over its own window. Raw only: ranges
  // beyond 7 days show the last 7 days.
  import { untrack } from 'svelte';
  import { getJSON, type ReqRates, type ServerInfo } from '../api';
  import { formatCount, formatDurationS } from '../format';
  import ChartBox from './ChartBox.svelte';
  import LineChart from './LineChart.svelte';
  import { Loader, refreshMs } from './loader.svelte';
  import { RANGE_NAME, rawOnlyWindow, reqrateUrl, type RangeKey } from './ranges';
  import { rateTable, type Table } from './transform';

  let { server, range }: { server: ServerInfo; range: RangeKey } = $props();

  interface Loaded {
    range: RangeKey;
    table: Table;
    averageOverS: number | null;
    truncated: boolean;
    xRange: [number, number];
  }
  const loader = new Loader<Loaded>();

  async function fetchOnce(s: ServerInfo, r: RangeKey): Promise<Loaded> {
    const now = Date.now();
    const w = rawOnlyWindow(r, now);
    const rr = await getJSON<ReqRates>(reqrateUrl(s.id, r, now));
    return {
      range: r,
      table: rateTable(rr.rates),
      averageOverS: rr.average_over_s,
      truncated: w.truncated,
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
</script>

<ChartBox
  testid="chart-reqrate"
  title="Requests"
  subject={server.label}
  meta={v ? `${v.table.points} values · ${v.truncated ? '7d' : v.range}` : undefined}
  loading={loader.loading}
  error={loader.error}
  empty={v !== null && v.table.points === 0}
>
  {#if v && v.table.points > 0}
    <LineChart
      table={v.table}
      name="req/s"
      unit="req/s"
      format={(x) => `${formatCount(x)} req/s`}
      xRange={v.xRange}
      colour={1}
      resolution={v.averageOverS !== null && v.averageOverS > 0 ? 1 / v.averageOverS : 1}
      label="NTP requests per second of {server.label}"
    />
  {/if}
  {#snippet caption()}
    {#if v}
      NTP req/s from the device’s request counter{#if v.averageOverS !== null}, each value averaged over its own window
        (typically {formatDurationS(v.averageOverS)}){/if}. {v.table.points} values.
      {#if v.truncated}Raw series only: last 7 days only (no aggregates exist for this series).{:else}{RANGE_NAME[v.range]}.{/if}
    {/if}
  {/snippet}
</ChartBox>
