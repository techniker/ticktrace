<script lang="ts">
  // Servers: the list (/admin/servers), a new one (/admin/servers/new) and
  // one server with its SNMP block, a test and its removal
  // (/admin/servers/<id>).
  import Confirm from '../Confirm.svelte';
  import { ApiError } from '../client';
  import { type Server } from '../manage';
  import type { PageProps } from '../pages';
  import { navigate } from '../../router.svelte';
  import ServerFields from '../ServerFields.svelte';
  import { errorText, session } from '../session.svelte';
  import SnmpPanel from '../SnmpPanel.svelte';
  import TestNow from '../TestNow.svelte';

  let { rest }: PageProps = $props();

  const view = $derived(rest.length === 0 ? 'list' : rest.length === 1 && rest[0] === 'new' ? 'new' : rest.length === 1 && /^[1-9]\d{0,15}$/.test(rest[0]) ? 'one' : 'unknown');
  const id = $derived(view === 'one' ? Number(rest[0]) : null);

  let servers = $state<Server[] | null>(null);
  let server = $state<Server | null>(null);
  let missing = $state(false);
  let error = $state<string | null>(null);
  let note = $state<string | null>(null);
  let notice = $state<string | null>(null);
  let deleting = $state(false);
  let deleteError = $state<string | null>(null);
  let busy = $state(false);
  // A message for the view a save or delete leads to.
  let carry: string | null = null;
  // Counts saves that changed the SNMP block behind its form's back.
  let snmpRun = $state(0);
  // Counts reloads asked for after a version conflict; the forms start over.
  let formRun = $state(0);

  async function reload() {
    if (id === null) return;
    note = notice = null;
    await loadOne(id);
    formRun++;
  }

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';

  async function loadList() {
    error = null;
    try {
      servers = (await session.api.get<{ servers: Server[] }>('servers')).servers;
    } catch (e) {
      if (!quiet(e)) error = errorText(e);
    }
  }

  async function loadOne(n: number) {
    error = null;
    missing = false;
    server = null;
    try {
      server = await session.api.get<Server>(`servers/${n}`);
    } catch (e) {
      if (e instanceof ApiError && e.kind === 'not_found') missing = true;
      else if (!quiet(e)) error = errorText(e);
    }
  }

  $effect(() => {
    if (view === 'list') void loadList();
    else if (id !== null && server?.id !== id) void loadOne(id);
  });
  // Messages belong to the view they were written for.
  $effect(() => {
    void view;
    void id;
    return () => {
      notice = null;
      error = null;
      note = carry;
      carry = null;
    };
  });

  function created(s: Server) {
    server = s;
    carry = `Server ${s.label} added.`;
    navigate(`/admin/servers/${s.id}`);
  }

  function saved(s: Server) {
    server = s;
    note = 'Server saved.';
    // What the save did besides (the server's words): SNMP credentials cleared.
    notice = s.notice ?? null;
    if (s.notice) snmpRun++;
  }

  async function remove() {
    if (!server) return;
    busy = true;
    deleteError = null;
    try {
      await session.api.request('DELETE', `servers/${server.id}`);
      deleting = false;
      carry = `Server ${server.label} deleted.`;
      server = null;
      navigate('/admin/servers');
    } catch (e) {
      deleteError = errorText(e);
    } finally {
      busy = false;
    }
  }
</script>

{#if view === 'list'}
  <div class="adm-head">
    <h1>Servers</h1>
    <a class="adm-btn" href="/admin/servers/new" data-testid="server-add">Add server</a>
  </div>
  {#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="servers-note">{note}</p>{/if}
  {#if error}<p class="adm-msg" data-kind="error" role="alert">{error}</p>{/if}
  {#if servers === null}
    {#if !error}<p class="adm-muted" role="status">Loading…</p>{/if}
  {:else if servers.length === 0}
    <p class="adm-muted" data-testid="servers-empty">No server yet. Add the first one.</p>
  {:else}
    <div class="adm-table-wrap">
      <table class="adm-table" data-testid="servers-table">
        <thead>
          <tr><th>Label</th><th>Address</th><th>Status</th><th>Public</th><th>Reference</th><th>SNMP</th><th class="num">Interval</th></tr>
        </thead>
        <tbody>
          {#each servers as s (s.id)}
            <tr data-testid="server-row-{s.id}">
              <td><a href="/admin/servers/{s.id}">{s.label}</a></td>
              <td>{s.host}:{s.port}</td>
              <td>
                {#if !s.enabled}
                  <span class="adm-tag">not measured</span>
                {:else if s.state === 'refused'}
                  <span class="adm-tag" data-kind="bad">refused</span>
                {:else if s.backoff_mult > 1}
                  <span class="adm-tag" data-kind="warn">back-off ×{s.backoff_mult}</span>
                {:else}
                  <span class="adm-tag" data-kind="ok">{s.state}</span>
                {/if}
              </td>
              <td>{s.public ? 'yes' : 'no'}</td>
              <td>{s.reference ? 'yes' : 'no'}</td>
              <td>{s.snmp ? (s.snmp.enabled ? `set (v${s.snmp.version})` : `set (v${s.snmp.version}, off)`) : 'not set'}</td>
              <td class="num">{s.effective_interval_s} s</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
{:else if view === 'new'}
  <p class="adm-crumb"><a href="/admin/servers">Servers</a> /</p>
  <h1>Add a server</h1>
  <section class="adm-panel">
    <ServerFields server={null} onsaved={created} />
  </section>
{:else if view === 'one'}
  <p class="adm-crumb"><a href="/admin/servers">Servers</a> /</p>
  {#if missing}
    <h1>Server not found</h1>
    <p>There is no server with this number (any more).</p>
  {:else if error}
    <p class="adm-msg" data-kind="error" role="alert">{error}</p>
  {:else if !server}
    <p class="adm-muted" role="status">Loading…</p>
  {:else}
    <div class="adm-head">
      <h1 data-testid="server-title">{server.label}</h1>
      <span class="adm-muted">{server.host}:{server.port}</span>
    </div>
    <p class="adm-muted" data-testid="server-effective-interval">
      Measured every {server.effective_interval_s} s{server.backoff_mult > 1
        ? ` (configured ${server.interval_s} s × back-off ${server.backoff_mult})`
        : server.effective_interval_s !== server.interval_s
          ? ` (configured ${server.interval_s} s; the reference follows the other servers' epochs)`
          : ''}.
    </p>
    {#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="server-note">{note}</p>{/if}
    {#if notice}<p class="adm-msg" data-kind="warn" role="status" data-testid="server-notice">{notice}</p>{/if}
    {#if server.state === 'refused' || server.backoff_mult > 1}
      <p class="adm-msg" data-kind="warn" role="status">
        {server.state === 'refused' ? 'This server refused our requests.' : `This server asked us to slow down: back-off ×${server.backoff_mult}.`}
        Measured every {server.effective_interval_s} s. It can be reset on the <a href="/admin/health">health page</a>.
      </p>
    {/if}

    {#key `${server.id}/${formRun}`}
      <section class="adm-panel" aria-labelledby="srv-h-fields">
        <h2 id="srv-h-fields">Server</h2>
        <ServerFields {server} onsaved={saved} onreload={reload} />
      </section>

      <section class="adm-panel" aria-labelledby="srv-h-snmp" data-testid="snmp-panel">
        <h2 id="srv-h-snmp">SNMP</h2>
        {#key snmpRun}
          <SnmpPanel {server} onchanged={(s) => ((server = s), (note = null), (notice = null))} onreload={reload} />
        {/key}
      </section>

      <section class="adm-panel" aria-labelledby="srv-h-test">
        <h2 id="srv-h-test">Test</h2>
        <TestNow {server} />
      </section>

      <section class="adm-panel" aria-labelledby="srv-h-delete">
        <h2 id="srv-h-delete">Delete</h2>
        <p class="adm-muted">Removes the server with its measurements, comparison data and SNMP data.</p>
        <div class="adm-actions">
          <button class="adm-btn" data-kind="danger" type="button" disabled={busy} onclick={() => ((deleting = true), (deleteError = null))} data-testid="server-delete">
            Delete server
          </button>
        </div>
      </section>
    {/key}

    <Confirm
      open={deleting}
      title="Delete {server.label}?"
      confirmLabel="Delete server"
      danger
      {busy}
      error={deleteError}
      onconfirm={remove}
      oncancel={() => (deleting = false)}
    >
      <p>{server.host}:{server.port} and everything measured for it are deleted. This cannot be undone.</p>
    </Confirm>
  {/if}
{:else}
  <h1>Not found</h1>
  <p><a href="/admin/servers">Back to the servers</a></p>
{/if}
