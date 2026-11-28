<script lang="ts">
  // A key-value list (.kv): muted keys, plain values; one column on phones.
  // `cols` 2 puts two pairs side by side from 900 px.
  import type { Snippet } from 'svelte';

  let { cols = 1, testid, class: cls = '', children }: { cols?: 1 | 2; testid?: string; class?: string; children: Snippet } =
    $props();
</script>

<dl class="kv {cls}" class:cols-2={cols === 2} data-testid={testid}>
  {@render children()}
</dl>
