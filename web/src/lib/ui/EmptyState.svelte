<script lang="ts">
  // An empty or not-found state: a panel with a title, one sentence and an
  // optional link back.
  import type { Snippet } from 'svelte';

  let {
    title,
    href,
    linkText,
    testid,
    level = 1,
    children,
  }: { title: string; href?: string; linkText?: string; testid?: string; level?: 1 | 2; children?: Snippet } = $props();
</script>

<div class="panel empty-state" data-testid={testid}>
  <svelte:element this={level === 1 ? 'h1' : 'h2'} class="empty-title">{title}</svelte:element>
  {#if children}<p>{@render children()}</p>{/if}
  {#if href}<p><a class="btn" data-kind="plain" {href}>{linkText ?? 'Back'}</a></p>{/if}
</div>

<style>
  .empty-state {
    align-items: flex-start;
    gap: var(--sp-2);
    max-width: 40rem;
    padding: var(--sp-5);
  }
  .empty-title {
    margin: 0;
    font-size: var(--fs-lg);
    font-weight: 600;
  }
  p {
    margin: 0;
    color: var(--text-muted);
  }
</style>
