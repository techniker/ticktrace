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
    <span class="chip stale" data-testid="stale" title="The latest evaluation is older than two probing intervals">stale</span>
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
    flex-wrap: wrap;
    gap: var(--sp-2);
    font-weight: 600;
  }
  .status > .swatch {
    width: 0.75rem;
    height: 0.75rem;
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
    border-color: var(--warn);
    color: var(--text);
    font-weight: 400;
  }
  .within {
    list-style: none;
    margin: var(--sp-1) 0 0;
    padding: 0;
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
</style>
