<script lang="ts">
  // A note or banner: a 3 px left rule in the tone (info, ok, warn, error).
  import type { Snippet } from 'svelte';

  let {
    kind = 'info',
    testid,
    role,
    title,
    class: cls = '',
    children,
  }: {
    kind?: 'info' | 'ok' | 'warn' | 'error';
    testid?: string;
    role?: 'status' | 'alert';
    title?: string;
    class?: string;
    children: Snippet;
  } = $props();
</script>

<p class="note {cls}" data-kind={kind} data-testid={testid} {role} {title}>{@render children()}</p>
