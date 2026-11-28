<script lang="ts">
  // Frame of one chart: a panel with the title and a short muted meta on
  // the right, state notes (loading, failed, empty), the plot, and the
  // explanatory caption in a closed "About this chart" disclosure, so
  // neighbouring panels keep equal heights. The subject (the server name)
  // is shown unless the page already names it (GraphSection on the server
  // page sets the context).
  import { getContext, type Snippet } from 'svelte';
  import { SHOW_SUBJECT } from './context';

  let {
    testid,
    title,
    subject,
    meta,
    loading = false,
    error = null,
    empty = false,
    emptyText = 'No data in this range.',
    actions,
    children,
    caption,
  }: {
    testid: string;
    title: string;
    subject?: string;
    meta?: string;
    loading?: boolean;
    error?: string | null;
    empty?: boolean;
    emptyText?: string;
    actions?: Snippet;
    children?: Snippet;
    caption?: Snippet;
  } = $props();

  const showSubject = getContext<boolean | undefined>(SHOW_SUBJECT) ?? true;
</script>

<figure class="panel box" data-testid={testid}>
  <figcaption class="head">
    <span class="title">{title}{#if subject && showSubject}<span class="subject">{` — ${subject}`}</span>{/if}</span>
    <span class="meta">
      {#if loading}<span aria-live="polite">loading…</span>{:else if meta}{meta}{/if}
    </span>
    {#if actions}<span class="actions">{@render actions()}</span>{/if}
  </figcaption>
  {#if error}<p class="note" data-kind="warn" role="status">{error}</p>{/if}
  {#if empty && !loading}<p class="muted empty" data-testid="chart-empty">{emptyText}</p>{/if}
  <div class="plot">{@render children?.()}</div>
  {#if caption}
    <details class="disclose">
      <summary>About this chart</summary>
      <div class="caption" data-testid="chart-caption">{@render caption()}</div>
    </details>
  {/if}
</figure>

<style>
  .box {
    height: 100%;
  }
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-3);
    margin-bottom: var(--sp-2);
  }
  .title {
    font-weight: 600;
    min-width: 0;
  }
  .subject {
    font-weight: 400;
    color: var(--text-muted);
  }
  .meta {
    margin-left: auto;
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .actions {
    display: inline-flex;
    flex-wrap: wrap;
    gap: var(--sp-2);
  }
  .note {
    margin: 0 0 var(--sp-2);
  }
  .empty {
    margin: var(--sp-2) 0;
    font-size: var(--fs-sm);
  }
  .plot {
    min-width: 0;
  }
  details.disclose {
    margin-top: auto;
    padding-top: var(--sp-2);
  }
  .caption {
    padding: var(--sp-1) 0 0;
    line-height: 1.5;
  }
</style>
