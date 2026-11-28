<script lang="ts">
  // The page header of the public pages and the admin area: brand, nav and
  // tools (the theme switch, and in the admin area the user line and Sign
  // out). Below the collapse width (720 px public, 1100 px admin) it is one
  // row with the brand and a Menu button; the button opens a full-width
  // sheet with the same nav links and tools. The nav and tools exist once
  // in the page, so every control keeps one identity at every width.
  // `inlineNav` false hides the nav above the collapse width (the admin
  // area shows it as a side column there).
  import type { Snippet } from 'svelte';
  import ThemeToggle from '../ThemeToggle.svelte';

  let {
    brandHref = '/',
    brandTestid,
    brand,
    links,
    navLabel,
    collapse = 'md',
    inlineNav = true,
    tools,
  }: {
    brandHref?: string;
    brandTestid?: string;
    brand: Snippet;
    links: { href: string; label: string; current: boolean }[];
    navLabel: string;
    collapse?: 'md' | 'lg';
    inlineNav?: boolean;
    tools?: Snippet;
  } = $props();

  let open = $state(false);
  const sheetId = $derived(`topbar-sheet-${navLabel.toLowerCase().replace(/\W+/g, '-')}`);

  function onKey(e: KeyboardEvent) {
    if (e.key === 'Escape' && open) open = false;
  }
  // A followed link closes the sheet (the page changes underneath).
  function onSheetClick(e: MouseEvent) {
    if ((e.target as Element).closest('a')) open = false;
  }
</script>

<svelte:window onkeydown={onKey} />

<header class="topbar" data-collapse={collapse} class:open class:no-inline-nav={!inlineNav}>
  <div class="row">
    <a class="brand" href={brandHref} data-testid={brandTestid}>{@render brand()}</a>
    <button
      type="button"
      class="menu-btn"
      aria-expanded={open}
      aria-controls={sheetId}
      data-testid="menu-toggle"
      onclick={() => (open = !open)}
    >
      <span class="bars" aria-hidden="true"><span></span><span></span><span></span></span>
      <span>{open ? 'Close' : 'Menu'}</span>
    </button>
    <!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
    <div class="sheet" id={sheetId} onclick={onSheetClick}>
      {#if links.length > 0}
        <nav aria-label={navLabel}>
          {#each links as l (l.href)}
            <a href={l.href} aria-current={l.current ? 'page' : undefined}>{l.label}</a>
          {/each}
        </nav>
      {/if}
      <div class="tools">
        {@render tools?.()}
        <ThemeToggle />
      </div>
    </div>
  </div>
</header>

<style>
  .topbar {
    border-bottom: 1px solid var(--rule);
  }
  .row {
    display: flex;
    align-items: center;
    gap: var(--sp-2) var(--sp-6);
    min-height: 3.5rem;
  }
  .brand {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
    min-height: var(--tap);
    color: var(--text);
    font-weight: 700;
    text-decoration: none;
    overflow-wrap: anywhere;
  }
  .sheet {
    display: flex;
    flex: 1;
    align-items: center;
    gap: var(--sp-2) var(--sp-6);
    min-width: 0;
  }
  nav {
    display: flex;
    flex-wrap: wrap;
    gap: 0 var(--sp-5);
  }
  nav a {
    display: inline-flex;
    align-items: center;
    min-height: 2.25rem;
    color: var(--text-muted);
    text-decoration: none;
    border-bottom: 2px solid transparent;
  }
  nav a:hover {
    color: var(--text);
  }
  nav a[aria-current='page'] {
    color: var(--text);
    border-bottom-color: var(--accent);
  }
  .tools {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2) var(--sp-4);
    margin-left: auto;
  }
  .menu-btn {
    display: none;
    align-items: center;
    gap: var(--sp-2);
    min-width: var(--tap);
    min-height: var(--tap);
    margin-left: auto;
    padding: 0 var(--sp-3);
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    background: var(--surface);
    color: var(--text);
    font: inherit;
    font-size: var(--fs-sm);
    cursor: pointer;
  }
  .bars {
    display: inline-grid;
    gap: 3px;
  }
  .bars span {
    display: block;
    width: 1rem;
    height: 2px;
    background: currentColor;
  }
  .no-inline-nav nav {
    display: none;
  }

  /* Collapsed: one row, the sheet opens below it. */
  @media (max-width: 719.98px) {
    .topbar[data-collapse='md'] .row {
      flex-wrap: wrap;
    }
    .topbar[data-collapse='md'] .menu-btn {
      display: inline-flex;
    }
    .topbar[data-collapse='md'] .sheet {
      display: none;
    }
    .topbar[data-collapse='md'].open .sheet {
      display: flex;
      flex-basis: 100%;
      flex-direction: column;
      align-items: stretch;
      gap: var(--sp-3);
      padding: var(--sp-2) 0 var(--sp-4);
      border-top: 1px solid var(--rule);
    }
    .topbar[data-collapse='md'] nav {
      display: flex;
      flex-direction: column;
    }
    .topbar[data-collapse='md'] nav a {
      min-height: 3rem;
      padding-left: var(--sp-3);
      border-bottom: 0;
      border-left: 3px solid transparent;
    }
    .topbar[data-collapse='md'] nav a[aria-current='page'] {
      border-left-color: var(--accent);
      background: var(--surface);
    }
    .topbar[data-collapse='md'] .tools {
      margin-left: 0;
      padding: var(--sp-2) var(--sp-3) 0;
      border-top: 1px solid var(--rule);
    }
  }
  @media (max-width: 1099.98px) {
    .topbar[data-collapse='lg'] .row {
      flex-wrap: wrap;
    }
    .topbar[data-collapse='lg'] .menu-btn {
      display: inline-flex;
    }
    .topbar[data-collapse='lg'] .sheet {
      display: none;
    }
    .topbar[data-collapse='lg'].open .sheet {
      display: flex;
      flex-basis: 100%;
      flex-direction: column;
      align-items: stretch;
      gap: var(--sp-3);
      padding: var(--sp-2) 0 var(--sp-4);
      border-top: 1px solid var(--rule);
    }
    .topbar[data-collapse='lg'] nav {
      display: grid;
      grid-template-columns: repeat(auto-fill, minmax(min(100%, 12rem), 1fr));
      gap: 0 var(--sp-4);
    }
    .topbar[data-collapse='lg'] nav a {
      min-height: 3rem;
      padding-left: var(--sp-3);
      border-bottom: 0;
      border-left: 3px solid transparent;
    }
    .topbar[data-collapse='lg'] nav a[aria-current='page'] {
      border-left-color: var(--accent);
      background: var(--surface);
    }
    .topbar[data-collapse='lg'] .tools {
      margin-left: 0;
      padding: var(--sp-2) var(--sp-3) 0;
      border-top: 1px solid var(--rule);
    }
  }
</style>
