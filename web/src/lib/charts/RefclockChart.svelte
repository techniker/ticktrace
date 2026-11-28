<script lang="ts">
  // The device's own refclock offset as reported over SNMP (exact integer
  // ns every poll: the LTNG string parsed, or the MEINBERG-OS integer of the
  // refclock row the snapshot names; change-only text rows are not values).
  // This is the device's internal measurement, not the monitor's. Raw only:
  // ranges beyond 7 days show the last 7 days.
  import { untrack } from 'svelte';
  import {
    getJSON,
    getOptional,
    numericPoints,
    refclockMetric,
    type MetricPoint,
    type ServerInfo,
    type Snmp,
  } from '../api';
  import { formatExactNs } from '../format';
  import ChartBox from './ChartBox.svelte';
  import LineChart from './LineChart.svelte';
  import { Loader, refreshMs } from './loader.svelte';
  import { RANGE_NAME, rawOnlyWindow, refclockUrl, type RangeKey } from './ranges';
  import { refclockTable, type Table } from './transform';

  let { server, range }: { server: ServerInfo; range: RangeKey } = $props();

  interface Loaded {
    range: RangeKey;
    table: Table;
    truncated: boolean;
    xRange: [number, number];
  }
  const loader = new Loader<Loaded>();

  async function fetchOnce(s: ServerInfo, r: RangeKey): Promise<Loaded> {
    const now = Date.now();
    const w = rawOnlyWindow(r, now);
    // The profile (and, for MEINBERG-OS, the refclock row) names the metric.
    const metric = refclockMetric(await getOptional<Snmp>(`/api/v1/servers/${s.id}/snmp`));
    const m = metric ? await getJSON<{ points: MetricPoint[] }>(refclockUrl(s.id, r, now, metric)) : { points: [] };
    return {
      range: r,
      table: refclockTable(numericPoints(m.points)),
      truncated: w.truncated,
      xRange: [w.fromMs / 1000, w.toMs / 1000],
    };
  }

  $effect(() => {
    const s = server;
    const r = range;
    untrack(() => {
      void loader.run(() => fetchOnce(s, r));
    });
    const t = setInterval(() => void loader.run(() => fetchOnce(s, r)), refreshMs(r));
    return () => {
      clearInterval(t);
      loader.cancel();
    };
  });

  const v = $derived(loader.value);
</script>

<ChartBox
  testid="chart-refclock"
  title="Device refclock offset"
  subject={server.label}
  meta={v ? `${v.table.points} values · ${v.truncated ? '7d' : v.range}` : undefined}
  loading={loader.loading}
  error={loader.error}
  empty={v !== null && v.table.points === 0}
  emptyText="No device refclock offset recorded in this range (reported by the LTNG and MEINBERG-OS profiles)."
>
  {#if v && v.table.points > 0}
    <LineChart
      table={v.table}
      name="refclock offset"
      unit="ns"
      format={formatExactNs}
      xRange={v.xRange}
      colour={2}
      label="Device refclock offset of {server.label}"
    />
  {/if}
  {#snippet caption()}
    {#if v}
      The device refclock offset as the device reports it (its internal measurement, not the monitor’s), exact integer
      ns. {v.table.points} values.
      {#if v.truncated}Raw series only: last 7 days only (no aggregates exist for this series).{:else}{RANGE_NAME[v.range]}.{/if}
    {/if}
  {/snippet}
</ChartBox>
