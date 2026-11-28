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
  <section class="content" data-testid="content" aria-labelledby="content-h">
    <div class="section-head"><h2 id="content-h">Information</h2></div>
    <div class="grid" class:has-links={cfg.links.length > 0} class:has-texts={cfg.texts.length > 0}>
      {#if cfg.texts.length > 0}
        <div class="texts">
          {#each cfg.texts as t, i (i)}
            <div class="panel text">{@html t.html}</div>
          {/each}
        </div>
      {/if}
      {#if cfg.links.length > 0}
        <nav class="panel links" aria-label="Links">
          <h3 class="group-label">Links</h3>
          <ul>
            {#each cfg.links as l, i (i)}
              <li><a href={l.url} rel="noopener noreferrer">{l.title}</a></li>
            {/each}
          </ul>
        </nav>
      {/if}
    </div>
  </section>
{/if}

<style>
  .grid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--sp-4);
    align-items: start;
  }
  @media (min-width: 720px) {
    .grid.has-links.has-texts {
      grid-template-columns: minmax(0, 2fr) minmax(0, 1fr);
    }
  }
  .texts {
    display: grid;
    gap: var(--sp-4);
  }
  .text :global(h1),
  .text :global(h2),
  .text :global(h3) {
    margin: 0 0 var(--sp-2);
    font-size: var(--fs-md);
    font-weight: 600;
  }
  .text :global(p) {
    margin: 0 0 var(--sp-3);
  }
  .text :global(ul),
  .text :global(ol) {
    margin: 0 0 var(--sp-3);
    padding-left: 1.2rem;
  }
  .text :global(:last-child) {
    margin-bottom: 0;
  }
  .text :global(pre),
  .text :global(code) {
    font-family: var(--font-mono);
  }
  .text :global(img) {
    max-width: 100%;
  }
  .text {
    overflow-wrap: anywhere;
  }
  ul {
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .links li a {
    display: inline-flex;
    align-items: center;
    min-height: 2rem;
    overflow-wrap: anywhere;
  }
  @media (max-width: 719.98px) {
    .links li a {
      min-height: var(--tap);
    }
  }
</style>
