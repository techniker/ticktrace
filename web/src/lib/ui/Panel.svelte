<script lang="ts">
  // A panel: surface, rule and radius from theme.css (.panel), with an
  // optional head (title, muted meta, actions on the right).
  import type { Snippet } from 'svelte';

  let {
    title,
    meta,
    level = 2,
    id,
    testid,
    tag = 'section',
    class: cls = '',
    head,
    actions,
    children,
  }: {
    title?: string;
    /** Muted text beside the title ("SNMP · mbgos · 2 min ago"). */
    meta?: string | Snippet;
    level?: 2 | 3;
    id?: string;
    testid?: string;
    tag?: 'section' | 'div' | 'article' | 'figure';
    class?: string;
    /** Replaces the title line (for titles with markup). */
    head?: Snippet;
    actions?: Snippet;
    children?: Snippet;
  } = $props();

  const hid = $derived(id ? `${id}-h` : undefined);
</script>

<svelte:element
  this={tag}
  class="panel {cls}"
  data-testid={testid}
  {id}
  aria-labelledby={title && tag === 'section' ? hid : undefined}
>
  {#if title || head || actions}
    <div class="panel-head">
      <div class="title">
        {#if head}
          {@render head()}
        {:else if title}
          <svelte:element this={level === 3 ? 'h3' : 'h2'} id={hid}>{title}</svelte:element>
        {/if}
        {#if meta}
          <span class="meta">{#if typeof meta === 'string'}{meta}{:else}{@render meta()}{/if}</span>
        {/if}
      </div>
      {#if actions}<div class="actions">{@render actions()}</div>{/if}
    </div>
  {/if}
  {@render children?.()}
</svelte:element>
