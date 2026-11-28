<script lang="ts">
  // The graphs of one server: offset history, Δ, and for Meinberg devices
  // (SNMP) request rate and device refclock offset, plus stability. With
  // `selectable`, a server selector picks the server (default: the first
  // public non-reference server).
  import { setContext, untrack } from 'svelte';
  import { SHOW_SUBJECT } from './context';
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

  // svelte-ignore state_referenced_locally
  setContext(SHOW_SUBJECT, selectable);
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
  <div class="section-head">
    <h2 id="graphs-h">Graphs</h2>
    <div class="controls">
      {#if selectable}
        <span class="field-inline">
          <label for="graph-server">Server</label>
          <select id="graph-server" class="ctl" value={id} onchange={(e) => (picked = Number((e.currentTarget as HTMLSelectElement).value))}>
            {#each servers as s (s.id)}<option value={s.id}>{s.label}{s.is_reference ? ' (reference)' : ''}</option>{/each}
          </select>
        </span>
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
  <p class="muted foot">
    Times in UTC. Aggregated ranges (7d and longer) show per-bucket values, as each chart's notes state.
  </p>
</section>

<style>
  .grid {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
    gap: var(--sp-4);
    align-items: stretch;
  }
  /* An odd last chart (stability) takes the full width. */
  .grid > :global(:last-child:nth-child(odd)) {
    grid-column: 1 / -1;
  }
  @media (max-width: 719.98px) {
    .grid {
      grid-template-columns: minmax(0, 1fr);
    }
  }
  .foot {
    margin: var(--sp-3) 0 0;
    font-size: var(--fs-xs);
  }
</style>
