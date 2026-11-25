<script lang="ts">
  // Stability statistic (OADEV, MDEV, TDEV or MTIE) of one server's series
  // over the selected range, on log-log axes with the confidence intervals
  // as error bars, and the labels the statistic rests on. While the server's
  // statistics slots are busy (503), it waits Retry-After and tries again, a
  // bounded number of times.
  import { untrack } from 'svelte';
  import type uPlot from 'uplot';
  import { getJSONOrBusy, type ServerInfo } from '../api';
  import Chart from './Chart.svelte';
  import ChartBox from './ChartBox.svelte';
  import type { ChartTheme } from '../palette';
  import { RANGE_NAME, statsUrl, type RangeKey, type StatKind, type StatSeries } from './ranges';
  import { axisStyle } from './specs';
  import {
    SERIES_NAMES,
    STAT_NAMES,
    busyRetry,
    isStale,
    loadedTitle,
    formatSeconds,
    formatStat,
    stabilityData,
    statsLabels,
    type StabilityData,
    type StatsResponse,
  } from './stability';

  let { server, range }: { server: ServerInfo; range: RangeKey } = $props();

  let stat = $state<StatKind>('tdev');
  let series = $state<StatSeries>('offset');

  const seriesOptions = $derived(
    (Object.keys(SERIES_NAMES) as StatSeries[]).filter((k) => k !== 'snmp_refclock_offset' || server.snmp),
  );

  let resp = $state.raw<{ id: number; range: RangeKey; r: StatsResponse; d: StabilityData } | null>(null);
  let loading = $state(false);
  let error = $state<string | null>(null);
  let busy = $state<string | null>(null);
  let gen = 0;
  let ctrl: AbortController | null = null;

  const MAX_RETRIES = 3;
  /** A long window can take a while to compute; the server answers 503 when it is busy anyway. */
  const STATS_TIMEOUT_MS = 60_000;

  async function load(id: number, se: StatSeries, st: StatKind, r: RangeKey) {
    const my = ++gen;
    ctrl?.abort();
    const c = new AbortController();
    ctrl = c;
    loading = true;
    error = null;
    busy = null;
    try {
      const url = statsUrl(id, se, st, r, Date.now());
      const out = await busyRetry(() => getJSONOrBusy<StatsResponse>(url, { signal: c.signal, timeoutMs: STATS_TIMEOUT_MS }), {
        maxRetries: MAX_RETRIES,
        sleep: (ms) => new Promise((res) => setTimeout(res, ms)),
        onBusy: (s) => {
          if (my === gen) busy = `statistics busy — retrying in ${s} s`;
        },
        cancelled: () => my !== gen,
      });
      if (my !== gen || out === null) return;
      if (out.busy) {
        // Nothing current to show: the previous selection's data is not shown under the new one.
        busy = 'statistics busy — try again later';
        resp = null;
        return;
      }
      busy = null;
      resp = { id, range: r, r: out.data, d: stabilityData(out.data) };
    } catch (err) {
      if (my !== gen) return;
      console.error('stats unavailable', err);
      error = 'Statistics unavailable.';
      resp = null;
    } finally {
      if (my === gen) loading = false;
    }
  }

  $effect(() => {
    if (!seriesOptions.includes(series)) series = 'offset';
  });

  $effect(() => {
    const id = server.id;
    const se = series;
    const st = stat;
    const r = range;
    untrack(() => void load(id, se, st, r));
    return () => {
      gen++;
      ctrl?.abort();
    };
  });

  const stale = $derived(
    resp !== null && isStale({ id: resp.id, series: resp.r.series, stat: resp.r.stat, range: resp.range }, { id: server.id, series, stat, range }),
  );
  const isTime = $derived(resp !== null && (resp.r.stat === 'tdev' || resp.r.stat === 'mtie'));
  const has = $derived(resp !== null && resp.d.values.some((v) => v !== null));

  function errorBars(get: () => StabilityData | null): uPlot.Plugin {
    return {
      hooks: {
        draw: (u) => {
          const d = get();
          if (!d) return;
          const ctx = u.ctx;
          const s = u.series[1];
          ctx.save();
          ctx.strokeStyle = typeof s.stroke === 'function' ? s.stroke(u, 1) as string : (s.stroke as string);
          ctx.lineWidth = Math.max(1, devicePixelRatio);
          const cap = 4 * devicePixelRatio;
          for (let i = 0; i < d.taus.length; i++) {
            const lo = d.lo[i];
            const hi = d.hi[i];
            if (lo === null || hi === null) continue;
            const x = u.valToPos(d.taus[i], 'x', true);
            const y0 = u.valToPos(lo, 'y', true);
            const y1 = u.valToPos(hi, 'y', true);
            ctx.beginPath();
            ctx.moveTo(x, y0);
            ctx.lineTo(x, y1);
            ctx.moveTo(x - cap, y0);
            ctx.lineTo(x + cap, y0);
            ctx.moveTo(x - cap, y1);
            ctx.lineTo(x + cap, y1);
            ctx.stroke();
          }
          ctx.restore();
        },
      },
    };
  }

  const make = $derived.by(() => {
    const time = isTime;
    const name = resp ? resp.r.stat.toUpperCase() : '';
    return (t: ChartTheme): Omit<uPlot.Options, 'width' | 'height'> => ({
      scales: {
        x: { time: false, distr: 3, log: 10 },
        y: { distr: 3, log: 10 },
      },
      axes: [
        {
          ...axisStyle(t),
          label: 'τ (averaging time)',
          labelSize: 18,
          values: (_u, splits) => splits.map((v) => (v == null ? '' : tauTick(v))),
        },
        {
          ...axisStyle(t),
          label: time ? `${name} (time)` : `${name} (fractional frequency)`,
          labelSize: 18,
          size: 78,
          values: (_u, splits) => splits.map((v) => (v == null ? '' : time ? formatSeconds(v, 1) : formatStat(v, 'oadev'))),
        },
      ],
      series: [
        { label: 'τ', value: (_u, v) => (v == null ? '—' : `${v} s`) },
        {
          label: name,
          stroke: t.series[1],
          width: 1.5,
          spanGaps: false,
          points: { show: true, size: 6 },
          value: (_u, v, _si, idx) => {
            if (v == null || idx == null || !resp) return '—';
            const lo = resp.d.lo[idx];
            const hi = resp.d.hi[idx];
            const f = time ? (x: number) => formatSeconds(x, 2) : (x: number) => formatStat(x, 'oadev');
            return lo !== null && hi !== null ? `${f(v)} (CI ${f(lo)} – ${f(hi)})` : f(v);
          },
        },
      ],
      cursor: { drag: { x: false, y: false } },
      plugins: [errorBars(() => resp?.d ?? null)],
    });
  });

  /** τ ticks (decades on the log axis) in seconds; exponent notation from 10⁴ s. */
  function tauTick(v: number): string {
    if (v < 1e4) return `${Number(v.toPrecision(3))} s`;
    return `${v.toExponential(0).replace('e+', 'e')} s`;
  }

  function retry() {
    void load(server.id, series, stat, range);
  }
</script>

<ChartBox testid="chart-stability" title="Stability — {server.label}" {loading} {error}>
  <div class="controls">
    <label>
      Statistic
      <select bind:value={stat}>
        {#each Object.keys(STAT_NAMES) as k (k)}<option value={k}>{k.toUpperCase()}</option>{/each}
      </select>
    </label>
    <label>
      Series
      <select bind:value={series}>
        {#each seriesOptions as k (k)}<option value={k}>{SERIES_NAMES[k]}</option>{/each}
      </select>
    </label>
  </div>
  {#if busy}
    <p class="warn small" role="status" data-testid="stability-busy">
      {busy}
      {#if !loading}<button type="button" onclick={retry}>retry</button>{/if}
    </p>
  {/if}
  {#if resp}
    {#if stale}
      <p class="muted small" role="status" data-testid="stability-stale">
        loading… still showing the previous selection: {loadedTitle(resp.r)}, {RANGE_NAME[resp.range]}.
      </p>
    {/if}
    <div class:stale>
    {#if has}
      <Chart
        {make}
        data={[resp.d.taus, resp.d.values] as uPlot.AlignedData}
        height={220}
        points={resp.d.values.filter((v) => v !== null).length}
        label="{loadedTitle(resp.r)} for {server.label}"
      />
    {:else}
      <p class="muted small" data-testid="stability-empty">
        Not enough data for {STAT_NAMES[resp.r.stat] ?? resp.r.stat} in the {RANGE_NAME[resp.range]} (N = {resp.r.n}).
      </p>
    {/if}
    <ul class="labels small" data-testid="stability-labels">
      {#each statsLabels(resp.r) as l (l)}<li>{l}</li>{/each}
      {#if resp.d.omitted > 0}<li>{resp.d.omitted} values ≤ 0 not shown on the log axis</li>{/if}
    </ul>
    </div>
  {/if}
  {#snippet caption()}
    {#if resp}
      {loadedTitle(resp.r)}, {RANGE_NAME[resp.range]}; log-log axes; error bars:
      confidence interval at the stated level where the API gives one.
    {/if}
  {/snippet}
</ChartBox>

<style>
  .controls {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem 1rem;
    font-size: 0.85rem;
    margin-bottom: 0.4rem;
  }
  select,
  button {
    font: inherit;
    background: var(--surface-2);
    color: var(--text);
    border: 1px solid var(--rule);
  }
  .stale {
    opacity: 0.4;
  }
  .labels {
    list-style: none;
    padding: 0;
    margin: 0.4rem 0 0;
    display: flex;
    flex-wrap: wrap;
    gap: 0.2rem 1rem;
    color: var(--text-muted);
  }
  .muted {
    color: var(--text-muted);
  }
  .warn {
    color: var(--warn);
  }
  .small {
    font-size: 0.8rem;
  }
</style>
