<script lang="ts">
  // Frame of one chart: title, state notes (loading, failed, empty) and the
  // caption that states what is shown.
  import type { Snippet } from 'svelte';

  let {
    testid,
    title,
    loading = false,
    error = null,
    empty = false,
    emptyText = 'No data in this range.',
    children,
    caption,
  }: {
    testid: string;
    title: string;
    loading?: boolean;
    error?: string | null;
    empty?: boolean;
    emptyText?: string;
    children?: Snippet;
    caption?: Snippet;
  } = $props();
</script>

<figure class="box" data-testid={testid}>
  <figcaption class="title">
    <span>{title}</span>
    {#if loading}<span class="muted small" aria-live="polite">loading…</span>{/if}
  </figcaption>
  {#if error}<p class="warn small" role="status">{error}</p>{/if}
  {#if empty && !loading}<p class="muted small" data-testid="chart-empty">{emptyText}</p>{/if}
  {@render children?.()}
  {#if caption}<p class="caption muted small" data-testid="chart-caption">{@render caption()}</p>{/if}
</figure>

<style>
  .box {
    margin: 0;
    border: 1px solid var(--rule);
    background: var(--surface);
    padding: 0.75rem;
    min-width: 0;
  }
  .title {
    display: flex;
    justify-content: space-between;
    gap: 1rem;
    font-weight: 600;
    font-size: 0.9rem;
    margin-bottom: 0.4rem;
  }
  .muted {
    color: var(--text-muted);
  }
  .warn {
    color: var(--warn);
  }
  .small {
    font-size: 0.8rem;
    font-weight: normal;
  }
  .caption {
    margin: 0.4rem 0 0;
  }
  p {
    margin: 0.2rem 0;
  }
</style>
