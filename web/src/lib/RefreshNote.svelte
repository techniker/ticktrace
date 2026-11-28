<script lang="ts">
  // Shown whenever the latest refresh failed: the page then shows older
  // data (a warning), or nothing yet (an error). With `onretry` it offers
  // to try again at once.
  import { utcString } from './format';

  let { error, okAt, onretry }: { error: string | null; okAt: number | null; onretry?: () => void } = $props();
</script>

{#if error}
  <div class="note row refresh" data-kind={okAt === null ? 'error' : 'warn'}>
    <span role="status" data-testid="refresh-note"
      >{error}{#if okAt !== null}{' '}(as of <span class="nw">{utcString(okAt)}</span>){:else}; no data loaded yet{/if}.</span
    >
    {#if onretry}<button type="button" class="btn" data-kind="plain" onclick={onretry}>Retry</button>{/if}
  </div>
{/if}

<style>
  .refresh {
    margin: 0 0 var(--sp-4);
  }
</style>
