<script lang="ts">
  // The status: colour always with its text label, plus the stale marker and
  // the limits the measurement can neither confirm nor rule out.
  import type { Status } from './api';
  import { limitName, statusLabel, statusTone, toneShape } from './status';

  let { status }: { status: Status | null } = $props();

  const state = $derived(status?.state ?? null);
</script>

<span class="status tone-{statusTone(state)}" data-testid="status" data-state={state ?? ''}>
  <span class="swatch" data-shape={toneShape(statusTone(state))} aria-hidden="true"></span>
  <span data-testid="status-label">{status ? statusLabel(state) : 'status unavailable'}</span>
  {#if status?.stale}
    <span class="stale" data-testid="stale" title="The latest evaluation is older than two probing intervals">stale</span>
  {/if}
</span>
{#if status && status.within_uncertainty_of_limit.length > 0}
  <ul class="within">
    {#each status.within_uncertainty_of_limit as l (l)}
      <li data-testid="within">within uncertainty of limit: {limitName(l, status.limit_basis)}</li>
    {/each}
  </ul>
{/if}

<style>
  .status {
    display: inline-flex;
    align-items: center;
    gap: 0.4rem;
    flex-wrap: wrap;
  }
  .swatch {
    width: 0.7rem;
    height: 0.7rem;
    border: 1px solid var(--rule);
    background: var(--text-muted);
    flex: none;
  }
  .tone-ok .swatch {
    background: var(--ok);
  }
  .tone-warn .swatch {
    background: var(--warn);
  }
  .tone-bad .swatch {
    background: var(--bad);
  }
  .tone-ok {
    color: var(--ok);
  }
  .tone-warn {
    color: var(--warn);
  }
  .tone-bad {
    color: var(--bad);
  }
  .tone-none {
    color: var(--text-muted);
  }
  .stale {
    color: var(--warn);
    border: 1px solid var(--warn);
    padding: 0 0.3rem;
    font-size: 0.85em;
  }
  .within {
    list-style: none;
    margin: 0.25rem 0 0;
    padding: 0;
    color: var(--text-muted);
    font-size: 0.85em;
  }
</style>
