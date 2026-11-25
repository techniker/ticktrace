<script lang="ts">
  import { onMount } from 'svelte';
  import { router, startRouter } from './router.svelte';
  import Dashboard from './routes/Dashboard.svelte';
  import Compare from './routes/Compare.svelte';
  import Server from './routes/Server.svelte';
  import Kiosk from './routes/Kiosk.svelte';
  import Graphs from './routes/Graphs.svelte';
  import NotFound from './routes/NotFound.svelte';
  import { loadConfig, type AppConfig } from './lib/config';
  import { DEFAULT_DASHBOARD, loadDashboard } from './lib/dashboard';
  import ThemeToggle from './lib/ThemeToggle.svelte';

  let appConfig = $state<AppConfig | null>(null);
  // The site title names the brand and the document (every route, the
  // kiosk included); "TickTrace" until the dashboard config has loaded and
  // when it is unset.
  let siteTitle = $state(DEFAULT_DASHBOARD.site_title);
  const route = $derived(router.route);

  onMount(startRouter);
  onMount(() => {
    void loadConfig().then((c) => (appConfig = c));
    void loadDashboard().then((c) => (siteTitle = c.site_title));
  });
  // The admin area names its own pages in the title.
  $effect(() => {
    if (route.name !== 'admin') document.title = siteTitle;
  });

  // The admin area is its own chunk, fetched only on /admin routes: public
  // visitors never download it.
  let adminApp = $state<Promise<typeof import('./admin/Admin.svelte')> | null>(null);
  $effect(() => {
    if (route.name === 'admin' && adminApp === null) adminApp = import('./admin/Admin.svelte');
  });
</script>

{#if route.name === 'clock'}
  {#key route.face}<Kiosk face={route.face} />{/key}
{:else if route.name === 'admin'}
  {#if adminApp}
    {#await adminApp}
      <p class="admin-wait" role="status">Loading…</p>
    {:then m}
      <m.default path={route.path} {siteTitle} />
    {:catch}
      <div class="admin-wait">
        <p role="alert">The admin area could not be loaded.</p>
        <button type="button" onclick={() => location.reload()}>Reload</button>
      </div>
    {/await}
  {/if}
{:else}
  <div class="shell">
    <header class="bar">
      <a class="brand" href="/" data-testid="brand">{siteTitle}</a>
      <nav aria-label="Main">
        <a href="/" aria-current={route.name === 'dashboard' ? 'page' : undefined}>Dashboard</a>
        <a href="/compare" aria-current={route.name === 'compare' ? 'page' : undefined}>Compare</a>
        <a href="/graphs" aria-current={route.name === 'graphs' ? 'page' : undefined}>Graphs</a>
      </nav>
      <div class="tools"><ThemeToggle /></div>
    </header>
    {#if appConfig?.monitor === 'disabled'}
      <p class="monitor-banner" role="status" data-testid="monitor-banner">
        Monitoring is disabled on this instance: it shows stored data only, nothing is being measured.
      </p>
    {/if}
    <main>
      {#if route.name === 'dashboard'}
        <Dashboard />
      {:else if route.name === 'compare'}
        <Compare />
      {:else if route.name === 'graphs'}
        <Graphs />
      {:else if route.name === 'server'}
        <Server id={route.id} />
      {:else}
        <NotFound />
      {/if}
    </main>
  </div>
{/if}

<style>
  .shell {
    max-width: 72rem;
    margin: 0 auto;
    padding: 0 1rem 2rem;
  }
  .bar {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.5rem 2rem;
    padding: 1rem 0;
    border-bottom: 1px solid var(--rule);
  }
  .brand {
    color: var(--text);
    font-weight: 700;
    text-decoration: none;
  }
  nav {
    display: flex;
    gap: 1.25rem;
  }
  .tools {
    margin-left: auto;
  }
  nav a {
    color: var(--text-muted);
    text-decoration: none;
  }
  nav a[aria-current='page'] {
    color: var(--text);
    border-bottom: 1px solid var(--accent);
  }
  main {
    padding-top: 1.5rem;
  }
  .admin-wait {
    max-width: 72rem;
    margin: 0 auto;
    padding: 1.5rem 1rem;
    color: var(--text-muted);
  }
  .monitor-banner {
    margin: 1rem 0 0;
    padding: 0.5rem 0.75rem;
    border: 1px solid var(--warn);
    color: var(--warn);
  }
</style>
