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
  import TopBar from './lib/ui/TopBar.svelte';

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
        <button class="btn" data-kind="plain" type="button" onclick={() => location.reload()}>Reload</button>
      </div>
    {/await}
  {/if}
{:else}
  <div class="shell">
    <TopBar
      brandTestid="brand"
      navLabel="Main"
      links={[
        { href: '/', label: 'Dashboard', current: route.name === 'dashboard' },
        { href: '/compare', label: 'Compare', current: route.name === 'compare' },
        { href: '/graphs', label: 'Graphs', current: route.name === 'graphs' },
      ]}
    >
      {#snippet brand()}{siteTitle}{/snippet}
    </TopBar>
    {#if appConfig?.monitor === 'disabled'}
      <p
        class="note monitor-banner"
        data-kind="warn"
        role="status"
        data-testid="monitor-banner"
        title="Monitoring is disabled on this instance: it shows stored data only, nothing is being measured."
      >
        Monitoring is disabled on this instance: stored data only.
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
    max-width: var(--content-max);
    margin: 0 auto;
    padding: 0 var(--gutter) var(--sp-7);
  }
  main {
    padding-top: var(--sp-5);
  }
  .admin-wait {
    max-width: var(--content-max);
    margin: 0 auto;
    padding: var(--sp-5) var(--gutter);
    color: var(--text-muted);
  }
  .monitor-banner {
    margin: var(--sp-3) 0 0;
  }
</style>
