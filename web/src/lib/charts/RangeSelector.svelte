<script lang="ts">
  import { RANGES, type RangeKey } from './ranges';

  let { value = $bindable(), label = 'Time range' }: { value: RangeKey; label?: string } = $props();
</script>

<div class="ranges" role="group" aria-label={label}>
  {#each RANGES as r (r)}
    <button type="button" aria-pressed={value === r} onclick={() => (value = r)}>{r}</button>
  {/each}
</div>

<style>
  .ranges {
    display: inline-flex;
    border: 1px solid var(--rule);
  }
  button {
    font: inherit;
    font-size: 0.85rem;
    background: var(--surface);
    color: var(--text-muted);
    border: 0;
    border-right: 1px solid var(--rule);
    padding: 0.25rem 0.7rem;
    cursor: pointer;
  }
  button:last-child {
    border-right: 0;
  }
  button[aria-pressed='true'] {
    background: var(--surface-2);
    color: var(--text);
    box-shadow: inset 0 -2px 0 var(--accent);
  }
</style>
