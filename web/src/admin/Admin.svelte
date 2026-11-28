<script lang="ts">
  // The admin area: everything under /admin. It is a separate chunk, loaded
  // by App.svelte on these routes only.
  //
  // What is shown follows the session, not the address: without a session
  // the login (at /admin/login), with a pending forced change the password
  // form (at /admin/password), else the page the address names. The address
  // is kept in step with that; the page asked for first is remembered and
  // opened after signing in.
  import { onMount, tick } from 'svelte';
  import './admin.css';
  import TopBar from '../lib/ui/TopBar.svelte';
  import EmptyState from '../lib/ui/EmptyState.svelte';
  import { leave, navigate } from '../router.svelte';
  import ForcedChange from './ForcedChange.svelte';
  import Login from './Login.svelte';
  import { findPage, pagePath } from './pages';
  import { pages } from './registry';
  import { session } from './session.svelte';

  let { path, siteTitle }: { path: string; siteTitle: string } = $props();

  const LOGIN = 'login';
  const PASSWORD = 'password';

  let returnTo: string | null = null;
  // Set while the user signs out: the next sign-in then starts at the start
  // page, not where the previous user was.
  let leaving = false;
  let main = $state<HTMLElement | null>(null);
  let busy = $state(false);

  onMount(() => void session.start());

  const phase = $derived(session.phase);
  const found = $derived(findPage(pages, path));

  $effect(() => {
    if (phase === 'login' || phase === 'totp') {
      if (path !== LOGIN) {
        if (path !== PASSWORD && !leaving) returnTo = path;
        leaving = false;
        navigate(pagePath(LOGIN), { replace: true });
      }
    } else if (phase === 'change') {
      if (path !== PASSWORD) navigate(pagePath(PASSWORD), { replace: true });
    } else if (phase === 'ready' && (path === LOGIN || path === PASSWORD)) {
      const to = returnTo ?? '';
      returnTo = null;
      navigate(pagePath(to), { replace: true });
    }
  });

  const title = $derived(
    phase === 'ready' ? (found?.page.title ?? 'Not found') : phase === 'change' ? 'New password' : 'Sign in',
  );
  $effect(() => {
    document.title = `${title} · ${siteTitle} admin`;
  });

  // A new page starts at its heading for keyboard and screen-reader users.
  let lastPath: string | null = null;
  $effect(() => {
    if (phase !== 'ready') return;
    const p = path;
    if (lastPath !== null && lastPath !== p) void tick().then(() => main?.focus());
    lastPath = p;
  });

  async function signOut() {
    if (busy) return;
    busy = true;
    leaving = true;
    returnTo = null;
    try {
      await session.logout();
    } finally {
      busy = false;
    }
  }
</script>

<div class="adm" data-testid="admin" data-phase={phase} class:with-side={phase === 'ready'}>
  <TopBar
    brandTestid="admin-brand"
    navLabel="Admin"
    collapse={phase === 'ready' ? 'lg' : 'md'}
    inlineNav={false}
    links={phase === 'ready' ? pages.map((p) => ({ href: pagePath(p.path), label: p.title, current: found?.page === p })) : []}
  >
    {#snippet brand()}{siteTitle}<small class="adm-badge">admin</small>{/snippet}
    {#snippet tools()}
      {#if phase === 'ready' && session.me}
        <span class="adm-user">Signed in as <b data-testid="admin-user">{session.me.username}</b></span>
        <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={() => leave(() => void signOut())} data-testid="admin-logout">
          Sign out
        </button>
      {/if}
    {/snippet}
  </TopBar>

  <div class="adm-body">
  {#if phase === 'ready'}
    <nav class="adm-side" aria-label="Admin sections">
      {#each pages as p (p.path)}
        <a href={pagePath(p.path)} aria-current={found?.page === p ? 'page' : undefined}>{p.title}</a>
      {/each}
    </nav>
  {/if}
  {#if phase === 'loading'}
    <p class="adm-main adm-muted" role="status">Loading…</p>
  {:else if phase === 'failed'}
    <div class="adm-main">
      <p class="adm-msg" data-kind="error" role="alert" data-testid="admin-failed">{session.failure}</p>
      <button class="adm-btn" data-kind="plain" type="button" onclick={() => void session.start()}>Try again</button>
    </div>
  {:else if phase === 'login' || phase === 'totp'}
    <main class="adm-main"><Login /></main>
  {:else if phase === 'change'}
    <main class="adm-main"><ForcedChange /></main>
  {:else}
    <main class="adm-main" tabindex="-1" bind:this={main}>
      {#if session.notice}
        <p class="adm-msg adm-notice" data-kind="ok" role="status" data-testid="admin-notice">
          <span>{session.notice}</span>
          <button class="adm-link" type="button" onclick={() => (session.notice = null)}>Dismiss</button>
        </p>
      {/if}
      {#if found}
        {@const Page = found.page.component}
        {#key found.page.path}
          <Page rest={found.rest} />
        {/key}
      {:else if path !== LOGIN && path !== PASSWORD}
        <EmptyState title="Not found" href="/admin" linkText="Back to the admin start page">There is no admin page at this address.</EmptyState>
      {/if}
    </main>
  {/if}
  </div>
</div>
