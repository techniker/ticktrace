<script lang="ts">
  // Shown whenever the latest refresh failed: the page then shows older data.
  import { utcString } from './format';

  let { error, okAt }: { error: string | null; okAt: number | null } = $props();
</script>

{#if error}
  <p class="refresh-note" role="status" data-testid="refresh-note">
    {error}{#if okAt !== null}{' '}(as of <span class="nw">{utcString(okAt)}</span>){:else}; no data loaded yet{/if}.
  </p>
{/if}

<style>
  .refresh-note {
    border: 1px solid var(--warn);
    color: var(--warn);
    padding: 0.5rem 0.75rem;
    margin: 0 0 1rem;
  }
  .nw {
    white-space: nowrap;
  }
</style>
