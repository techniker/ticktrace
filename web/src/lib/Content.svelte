<script lang="ts">
  // The admin's links and text blocks from /api/v1/dashboard. Text blocks are
  // HTML rendered on the server from Markdown, with raw HTML dropped there
  // (internal/api/dashboard.go); nothing else is inserted as HTML.
  import { onMount } from 'svelte';
  import { loadDashboard, type DashboardConfig } from './dashboard';

  let cfg = $state<DashboardConfig | null>(null);

  onMount(() => {
    void loadDashboard().then((c) => (cfg = c));
  });
</script>

{#if cfg && (cfg.texts.length > 0 || cfg.links.length > 0)}
  <section class="content" data-testid="content" aria-label="Information">
    {#each cfg.texts as t, i (i)}
      <div class="text">{@html t.html}</div>
    {/each}
    {#if cfg.links.length > 0}
      <nav aria-label="Links">
        <h2>Links</h2>
        <ul>
          {#each cfg.links as l, i (i)}
            <li><a href={l.url} rel="noopener noreferrer">{l.title}</a></li>
          {/each}
        </ul>
      </nav>
    {/if}
  </section>
{/if}

<style>
  .content {
    margin-top: 2rem;
    border-top: 1px solid var(--rule);
    padding-top: 1rem;
    display: grid;
    gap: 1rem;
  }
  .text :global(h1),
  .text :global(h2),
  .text :global(h3),
  h2 {
    font-size: 1rem;
    margin: 0 0 0.5rem;
  }
  .text :global(p) {
    margin: 0 0 0.6rem;
  }
  .text :global(pre),
  .text :global(code) {
    font-family: var(--font-mono);
  }
  .text :global(img) {
    max-width: 100%;
  }
  ul {
    margin: 0;
    padding-left: 1.2rem;
  }
</style>
