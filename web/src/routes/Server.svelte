<script lang="ts">
  // Server detail: the card, the current status with its reason, the
  // status timeline of the last 7 days, and the server's graphs.
  import { onMount } from 'svelte';
  import { Cards } from '../lib/cards.svelte';
  import { nsToMs, utcString } from '../lib/format';
  import ServerCard from '../lib/ServerCard.svelte';
  import StatusBadge from '../lib/StatusBadge.svelte';
  import { statusLabel, statusTone, toneShape } from '../lib/status';
  import RefreshNote from '../lib/RefreshNote.svelte';
  import { rows, segments } from '../lib/timeline';
  import GraphSection from '../lib/charts/GraphSection.svelte';

  let { id }: { id: string } = $props();

  const num = $derived(/^\d+$/.test(id) ? Number(id) : NaN);
  const cards = new Cards();
  onMount(() => (Number.isFinite(num) ? cards.start(num) : undefined));

  const server = $derived(cards.servers?.find((s) => s.id === num) ?? null);
  const data = $derived(cards.data[num] ?? null);
  const status = $derived(data?.status ?? null);
  const segs = $derived(status ? segments(status.timeline, cards.now) : []);
  const changes = $derived(status ? rows(status.timeline, cards.now) : []);
</script>

{#if !Number.isFinite(num) || (cards.servers !== null && server === null)}
  <h1>Server</h1>
  <p>No public server with id {id}.</p>
{:else if cards.error && !cards.servers}
  <RefreshNote error={cards.error} okAt={cards.okAt} />
{:else if server === null}
  <p class="muted">Loading…</p>
{:else}
  <h1>{server.label}</h1>
  <RefreshNote error={cards.error} okAt={cards.okAt} />
  <div class="layout" data-testid="server-layout">
    <ServerCard {server} {data} now={cards.now} />
    <section class="status" data-testid="status-detail" aria-labelledby="status-h">
      <h2 id="status-h">Status</h2>
      <StatusBadge {status} />
      {#if status}
        {#if status.reason}<p class="reason" data-testid="reason">{status.reason}</p>{/if}
        <p class="muted">
          {#if status.since_ns && status.state !== 'disabled'}<span data-testid="since">since <span class="nw">{utcString(nsToMs(status.since_ns))}</span></span>{/if}
          {#if status.as_of_ns}<br /><span data-testid="as-of">evaluated for the cycle of <span class="nw">{utcString(nsToMs(status.as_of_ns))}</span></span>{/if}
        </p>

        <h3>Last 7 days</h3>
        <div class="bar" data-testid="timeline-bar" role="img" aria-label="Status over the last 7 days; the list below names each change">
          {#each segs as s, i (i)}
            <span
              class="seg tone-{s.state === null ? 'unknown' : statusTone(s.state)}"
              data-state={s.state ?? 'unknown'}
              style:width="{s.pct}%"
              title="{s.state === null ? 'unknown' : statusLabel(s.state)}: {utcString(s.fromMs)} – {utcString(s.toMs)}"
            ></span>
          {/each}
        </div>
        <div class="axis muted"><span>7 days ago</span><span>now</span></div>
        {#if segs.some((s) => s.state === null)}
          <p class="muted small">Blank: no status recorded for that stretch.</p>
        {/if}
        {#if status.timeline.length === 0}
          <p class="muted">No status change recorded in the last 7 days.</p>
        {:else}
          <ol class="changes">
            {#each changes as ev, i (i)}
              <li data-testid={ev.opening ? 'timeline-opening' : 'timeline-entry'}>
                <time class="nw" datetime={new Date(ev.ms).toISOString()}>{utcString(ev.ms)}</time>
                <span class="label tone-{statusTone(ev.state)}"
                  ><span class="swatch" data-shape={toneShape(statusTone(ev.state))} aria-hidden="true"></span>{statusLabel(ev.state)}</span
                >
                {#if ev.opening}<span class="muted">(in force at window start)</span>{/if}
                {#if ev.reason}<span class="muted">— {ev.reason}</span>{/if}
              </li>
            {/each}
          </ol>
        {/if}
      {/if}
    </section>
  </div>
  <GraphSection servers={cards.servers ?? []} serverId={server.id} />
{/if}

<style>
  h1 {
    font-size: 1.2rem;
    margin: 0 0 1rem;
  }
  h2 {
    font-size: 1rem;
    margin: 0 0 0.5rem;
  }
  h3 {
    font-size: 0.9rem;
    margin: 1.25rem 0 0.4rem;
  }
  .layout {
    display: grid;
    grid-template-columns: minmax(0, 28rem) minmax(0, 1fr);
    gap: 1rem;
    align-items: start;
  }
  @media (max-width: 719.98px) {
    .layout {
      grid-template-columns: minmax(0, 1fr);
    }
  }
  .status {
    border: 1px solid var(--rule);
    background: var(--surface);
    padding: 1rem;
    min-width: 0;
  }
  .reason {
    margin: 0.4rem 0;
  }
  .muted {
    color: var(--text-muted);
  }
  .bar {
    display: flex;
    height: 1rem;
    border: 1px solid var(--rule);
    background: var(--surface-2);
  }
  .seg {
    display: block;
    height: 100%;
    min-width: 1px;
  }
  .seg.tone-ok {
    background: var(--ok);
  }
  .seg.tone-warn {
    background: var(--warn);
  }
  .seg.tone-bad {
    background: var(--bad);
  }
  .seg.tone-none {
    background: var(--text-muted);
  }
  .seg.tone-unknown {
    background: transparent;
  }
  .axis {
    display: flex;
    justify-content: space-between;
    font-size: 0.8em;
  }
  .nw {
    white-space: nowrap;
  }
  .small {
    font-size: 0.8em;
    margin: 0.2rem 0 0;
  }
  .changes {
    list-style: none;
    padding: 0;
    margin: 0.75rem 0 0;
    display: grid;
    gap: 0.3rem;
  }
  .changes li {
    border-top: 1px solid var(--rule);
    padding-top: 0.3rem;
    display: flex;
    flex-wrap: wrap;
    gap: 0.25rem 0.75rem;
  }
  .label {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
  }
  .swatch {
    width: 0.7rem;
    height: 0.7rem;
    border: 1px solid var(--rule);
    background: var(--text-muted);
  }
  .tone-ok {
    color: var(--ok);
  }
  .tone-ok .swatch {
    background: var(--ok);
  }
  .tone-warn {
    color: var(--warn);
  }
  .tone-warn .swatch {
    background: var(--warn);
  }
  .tone-bad {
    color: var(--bad);
  }
  .tone-bad .swatch {
    background: var(--bad);
  }
</style>
