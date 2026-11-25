<script lang="ts">
  // The graphs of one server: offset history, Δ, and for Meinberg devices
  // (SNMP) request rate and device refclock offset, plus stability. With
  // `selectable`, a server selector picks the server (default: the first
  // public non-reference server).
  import { untrack } from 'svelte';
  import type { ServerInfo } from '../api';
  import DeltaChart from './DeltaChart.svelte';
  import OffsetChart from './OffsetChart.svelte';
  import RangeSelector from './RangeSelector.svelte';
  import RateChart from './RateChart.svelte';
  import RefclockChart from './RefclockChart.svelte';
  import StabilityChart from './StabilityChart.svelte';
  import type { RangeKey } from './ranges';

  let {
    servers,
    serverId = null,
    selectable = false,
  }: { servers: ServerInfo[]; serverId?: number | null; selectable?: boolean } = $props();

  let range = $state<RangeKey>('1h');
  let picked = $state<number | null>(null);

  const defaultId = $derived((servers.find((s) => !s.is_reference) ?? servers[0])?.id ?? null);
  const id = $derived(selectable ? (picked ?? defaultId) : serverId);
  // The server list is reloaded every refresh; an unchanged server keeps its
  // object, so the charts do not reload (and stats are not recomputed) for
  // nothing.
  let server = $state.raw<ServerInfo | null>(null);
  $effect.pre(() => {
    const s = servers.find((x) => x.id === id) ?? null;
    const cur = untrack(() => server);
    if (s === null || cur === null || JSON.stringify(s) !== JSON.stringify(cur)) server = s;
  });
</script>

<section class="graphs" data-testid="graph-section" aria-labelledby="graphs-h">
  <div class="head">
    <h2 id="graphs-h">Graphs</h2>
    <div class="controls">
      {#if selectable}
        <label for="graph-server">Server</label>
        <select id="graph-server" value={id} onchange={(e) => (picked = Number((e.currentTarget as HTMLSelectElement).value))}>
          {#each servers as s (s.id)}<option value={s.id}>{s.label}{s.is_reference ? ' (reference)' : ''}</option>{/each}
        </select>
      {/if}
      <RangeSelector bind:value={range} />
    </div>
  </div>
  {#if server}
    {#key server.id}
      <div class="grid" data-testid="graph-grid">
        <OffsetChart {server} {range} />
        <DeltaChart {server} {servers} {range} />
        {#if server.snmp}
          <RateChart {server} {range} />
          <RefclockChart {server} {range} />
        {/if}
        <StabilityChart {server} {range} />
      </div>
    {/key}
  {:else}
    <p class="muted">No server to show.</p>
  {/if}
  <p class="muted small">
    Times in UTC. Aggregated ranges (7d and longer) show per-bucket values, as each caption states.
  </p>
</section>

<style>
  .graphs {
    margin-top: 2rem;
  }
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: 0.5rem 1rem;
    border-bottom: 1px solid var(--rule);
    padding-bottom: 0.4rem;
    margin-bottom: 0.75rem;
  }
  h2 {
    font-size: 1rem;
    margin: 0;
  }
  .controls {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.5rem 1rem;
    font-size: 0.85rem;
  }
  select {
    font: inherit;
    background: var(--surface-2);
    color: var(--text);
    border: 1px solid var(--rule);
  }
  .grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 30rem), 1fr));
    gap: 1rem;
    align-items: start;
  }
  @media (max-width: 719.98px) {
    .grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }
  .muted {
    color: var(--text-muted);
  }
  .small {
    font-size: 0.8rem;
  }
</style>
