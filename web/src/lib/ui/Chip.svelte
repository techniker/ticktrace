<script lang="ts">
  // A chip. Toned chips (ok, warn, bad, none) lead with the shape swatch
  // and keep their text in the text colour; neutral chips have a muted key
  // and a plain value. `href` makes it a link (the "+N" chip).
  import type { Snippet } from 'svelte';
  import type { Tone } from '../status';
  import { toneShape } from '../status';

  let {
    tone = 'neutral',
    label,
    title,
    testid,
    href,
    tag = 'span',
    class: cls = '',
    children,
  }: {
    tone?: Tone | 'neutral';
    label?: string;
    title?: string;
    testid?: string;
    href?: string;
    tag?: 'span' | 'li';
    class?: string;
    children?: Snippet;
  } = $props();
</script>

{#if href}
  <a class="chip {cls}" {href} {title} data-testid={testid}>{@render children?.()}</a>
{:else}
  <svelte:element this={tag} class="chip tone-{tone} {cls}" data-testid={testid} {title}
    >{#if tone !== 'neutral'}<span class="swatch" data-shape={toneShape(tone)} aria-hidden="true"></span>{/if}{#if label}<span
        class="k">{label}</span
      >{' '}{/if}{@render children?.()}</svelte:element
  >
{/if}
