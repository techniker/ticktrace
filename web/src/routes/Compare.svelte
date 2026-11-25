<script lang="ts">
  // Comparison: Δ of all public servers against the comparison base
  // (reference server or ensemble median, as the API reports it), overlaid,
  // and the correlation matrix of the Δ series (Pearson r over time-aligned
  // epochs, N pairs per cell).
  import { onMount, untrack } from 'svelte';
  import { fetchServers, getJSON, type Matrix, type ServerInfo } from '../lib/api';
  import { REFRESH_MS } from '../lib/cards.svelte';
  import BandChart from '../lib/charts/BandChart.svelte';
  import ChartBox from '../lib/charts/ChartBox.svelte';
  import { bucketName, loadDelta, type DeltaLoaded } from '../lib/charts/delta';
  import { Loader, refreshMs } from '../lib/charts/loader.svelte';
  import { matrixRows } from '../lib/charts/matrix';
  import RangeSelector from '../lib/charts/RangeSelector.svelte';
  import { RANGE_NAME, matrixUrl, rawOnlyWindow, type RangeKey } from '../lib/charts/ranges';
  import type { BandGroup } from '../lib/charts/transform';

  let range = $state<RangeKey>('1h');
  /** The ± u bands; off by default so the Δ lines set the scale. */
  let bands = $state(false);
  let servers = $state.raw<ServerInfo[] | null>(null);
  let serversError = $state<string | null>(null);

  // The server list is reloaded at the cards' cadence. An unchanged list
  // keeps its array, so the charts and the matrix do not reload for nothing.
  function loadServers() {
    fetchServers().then(
      (s) => {
        serversError = null;
        if (servers === null || JSON.stringify(s) !== JSON.stringify(servers)) servers = s;
      },
      (err) => {
        console.error('compare: servers unavailable', err);
        serversError =
          servers === null ? 'The server list could not be loaded.' : 'The server list could not be refreshed.';
      },
    );
  }

  onMount(() => {
    loadServers();
    const t = setInterval(loadServers, REFRESH_MS);
    return () => clearInterval(t);
  });

  interface Overlay {
    first: DeltaLoaded;
    groups: BandGroup[];
    /** Servers whose Δ could not be loaded. */
    failed: string[];
  }

  async function loadOverlay(list: ServerInfo[], r: RangeKey): Promise<Overlay> {
    const now = Date.now();
    const res = await Promise.all(
      list.map((s) =>
        loadDelta(s, r, list, now).then(
          (d) => ({ s, d }),
          (err) => {
            console.error(`compare: Δ of ${s.label} unavailable`, err);
            return { s, d: null };
          },
        ),
      ),
    );
    const ok = res.filter((x): x is { s: ServerInfo; d: DeltaLoaded } => x.d !== null);
    if (ok.length === 0) throw new Error('no Δ could be loaded');
    return {
      first: ok[0].d,
      groups: ok.flatMap((x) => x.d.groups),
      failed: res.filter((x) => x.d === null).map((x) => x.s.label),
    };
  }

  interface MatrixLoaded {
    range: RangeKey;
    m: Matrix;
    truncated: boolean;
  }

  const overlay = new Loader<Overlay>();
  const matrix = new Loader<MatrixLoaded>();

  $effect(() => {
    const list = servers;
    const r = range;
    if (!list) return;
    const go = () => {
      void overlay.run(() => loadOverlay(list, r));
      void matrix.run(async () => ({
        range: r,
        m: await getJSON<Matrix>(matrixUrl(r, Date.now())),
        truncated: rawOnlyWindow(r, Date.now()).truncated,
      }));
    };
    untrack(go);
    const t = setInterval(go, refreshMs(r));
    return () => {
      clearInterval(t);
      overlay.cancel();
      matrix.cancel();
    };
  });

  const ov = $derived(overlay.value);
  const shown = $derived(ov ? ov.groups.filter((g) => g.table.points > 0) : []);
  const points = $derived(shown.reduce((n, g) => n + g.table.points, 0));
  const bucket = $derived(ov ? bucketName(ov.first.source) : null);
  const rows = $derived(matrix.value && servers ? matrixRows(matrix.value.m, servers) : []);
</script>

<h1>Compare</h1>
<div class="head">
  <p class="muted">All public servers as Δ against the comparison base, and how their Δ series correlate.</p>
  <RangeSelector bind:value={range} />
</div>
{#if serversError}<p class="warn">{serversError}</p>{/if}

<ChartBox
  testid="chart-overlay"
  title="Δ of all servers"
  loading={overlay.loading}
  error={overlay.error}
  empty={ov !== null && points === 0}
>
  {#if ov && points > 0}
    <label class="bands-toggle">
      <input type="checkbox" bind:checked={bands} data-testid="bands-toggle" />
      {ov.first.source.kind === 'raw' ? 'show Δ ± u bands' : 'show min–max bands'}
    </label>
    <BandChart
      groups={shown}
      sym="Δ"
      bucketName={bucket}
      xRange={ov.first.xRange}
      single={false}
      showBands={bands}
      height={300}
      label="Δ of all public servers vs {ov.first.label}, {RANGE_NAME[ov.first.range]}"
    />
  {/if}
  {#snippet caption()}
    {#if ov}
      Δ = θ − θ of the base; base: {ov.first.label}. Series: {shown.map((g) => g.label).join(', ') || 'none'}.
      {#if ov.first.source.kind === 'raw'}
        Lines: Δ per epoch{#if bands}; shaded: Δ ± u of the comparison{:else}; the ± u bands are hidden (the scale fits
          the lines; u is in the legend){/if}. Legend: Δ ± u at the cursor.
      {:else}
        Lines: Δ with the smallest u per {bucket}{#if bands}; shaded: Δ min–max per {bucket} — the spread of Δ in the
          bucket, not uncertainty{/if}. Legend: Δ ± u of that sample and the min–max at the cursor. Time = bucket start.
      {/if}
      {points} values. {RANGE_NAME[ov.first.range]}.
      {#if ov.failed.length > 0}<br />Could not be loaded: {ov.failed.join(', ')}.{/if}
      {#if ov.first.note}<br />Note: {ov.first.note}{/if}
    {/if}
  {/snippet}
</ChartBox>

<section class="matrix-box" aria-labelledby="matrix-h">
  <h2 id="matrix-h">Correlation of Δ</h2>
  {#if matrix.error}<p class="warn small">{matrix.error}</p>{/if}
  {#if matrix.value}
    <div class="scroll">
      <table data-testid="matrix">
        <thead>
          <tr>
            <th scope="col"><span class="sr">server</span></th>
            {#each rows as r (r.id)}<th scope="col">{r.label}</th>{/each}
          </tr>
        </thead>
        <tbody>
          {#each rows as r (r.id)}
            <tr>
              <th scope="row">{r.label}</th>
              {#each r.cells as c (c.id)}
                <td data-testid="cell-{r.id}-{c.id}" class:na={c.r === 'n/a'}>
                  <span class="r">{c.r}</span>
                  <span class="n">N = {c.n}</span>
                </td>
              {/each}
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p class="muted small" data-testid="matrix-note">
      Pearson r of the Δ series ({matrix.value.m.mode === 'ensemble'
        ? 'vs ensemble median; every server has a Δ'
        : 'vs reference server; the reference has no Δ of its own and is left out'}) over the epochs in which both servers
      have a Δ; N is the number of such pairs. n/a: fewer than 10 pairs, or a constant
      series. The diagonal is each server with itself (N = its Δ count).
      {#if matrix.value.truncated}Window: last 7 days only (the matrix uses raw Δ, kept for 7-day requests at most).{:else}Window:
        {RANGE_NAME[matrix.value.range]}.{/if}
    </p>
  {:else if matrix.loading}
    <p class="muted small">Loading…</p>
  {/if}
</section>

<style>
  .bands-toggle {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    font-size: 0.85rem;
    color: var(--text-muted);
    margin-bottom: 0.5rem;
  }
  h1 {
    font-size: 1.2rem;
    margin: 0 0 0.5rem;
  }
  h2 {
    font-size: 1rem;
    margin: 0 0 0.5rem;
  }
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 0.5rem 1rem;
    margin-bottom: 1rem;
  }
  .head p {
    margin: 0;
  }
  .matrix-box {
    margin-top: 1.5rem;
    border: 1px solid var(--rule);
    background: var(--surface);
    padding: 0.75rem;
  }
  .scroll {
    overflow-x: auto;
  }
  table {
    border-collapse: collapse;
    font-size: 0.85rem;
  }
  th,
  td {
    border: 1px solid var(--rule);
    padding: 0.35rem 0.6rem;
    text-align: right;
    white-space: nowrap;
  }
  th[scope='row'] {
    text-align: left;
  }
  td .r {
    display: block;
    font-weight: 600;
  }
  td .n {
    display: block;
    color: var(--text-muted);
    font-size: 0.8em;
  }
  td.na .r {
    color: var(--text-muted);
    font-weight: normal;
  }
  .sr {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip: rect(0 0 0 0);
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
