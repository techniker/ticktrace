<script lang="ts">
  // A section head: h2 on the left, controls on the right, one rule under it.
  import type { Snippet } from 'svelte';

  let { title, id, controls }: { title: string; id?: string; controls?: Snippet } = $props();
</script>

<div class="section-head">
  <h2 {id}>{title}</h2>
  {#if controls}<div class="controls">{@render controls()}</div>{/if}
</div>
