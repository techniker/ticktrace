<script lang="ts">
  import EmptyState from '../../lib/ui/EmptyState.svelte';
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
  import DeviceApiPanel from '../DeviceApiPanel.svelte';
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
      <table class="adm-table" data-stack data-testid="servers-table">
        <thead>
          <tr><th>Label</th><th>Address</th><th>Status</th><th>Public</th><th>Reference</th><th>SNMP</th><th class="num">Interval</th></tr>
        </thead>
        <tbody>
          {#each servers as s (s.id)}
            <tr data-testid="server-row-{s.id}">
              <td data-head><a href="/admin/servers/{s.id}">{s.label}</a></td>
              <td data-label="Address">{s.host}:{s.port}</td>
              <td data-label="Status">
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
              <td data-label="Public">{s.public ? 'yes' : 'no'}</td>
              <td data-label="Reference">{s.reference ? 'yes' : 'no'}</td>
              <td data-label="SNMP">{s.snmp ? (s.snmp.enabled ? `set (v${s.snmp.version})` : `set (v${s.snmp.version}, off)`) : 'not set'}</td>
              <td class="num" data-label="Interval">{s.effective_interval_s} s</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
{:else if view === 'new'}
  <p class="adm-crumb"><a href="/admin/servers">Servers</a> /</p>
  <h1>Add a server</h1>
  <div class="adm-split">
    <section class="adm-panel">
      <ServerFields server={null} onsaved={created} />
    </section>
    <aside class="adm-aside adm-panel">
      <h2>Before you add</h2>
      <p class="adm-muted">
        The interval sets how often the server is measured: 64 s by default; below 64 s it is measured several times
        per epoch.
      </p>
      <p class="adm-muted">
        Operator limits (offset, root distance, delay, temperature) mark the server as outside its operator limit when
        a value leaves them; leave a limit empty for none. The temperature limit needs SNMP.
      </p>
      <p class="adm-muted">SNMP and the device API are set up on the server's page once it is saved.</p>
    </aside>
  </div>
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
      <div class="adm-split">
        <div class="adm-maincol">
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

          <section class="adm-panel" aria-labelledby="srv-h-api" data-testid="api-panel">
            <h2 id="srv-h-api">Device API (meinbergOS)</h2>
            <DeviceApiPanel {server} onreload={reload} />
          </section>
        </div>

        <div class="adm-aside">
          <section class="adm-panel" aria-labelledby="srv-h-summary">
            <h2 id="srv-h-summary">Summary</h2>
            <dl class="adm-facts">
              <dt>address</dt>
              <dd>{server.host}:{server.port}</dd>
              <dt>measured every</dt>
              <dd>{server.effective_interval_s} s</dd>
              <dt>status</dt>
              <dd>
                {#if !server.enabled}
                  <span class="adm-tag">not measured</span>
                {:else if server.state === 'refused'}
                  <span class="adm-tag" data-kind="bad">refused</span>
                {:else if server.backoff_mult > 1}
                  <span class="adm-tag" data-kind="warn">back-off ×{server.backoff_mult}</span>
                {:else}
                  <span class="adm-tag" data-kind="ok">{server.state}</span>
                {/if}
              </dd>
              <dt>public</dt>
              <dd>{server.public ? 'yes' : 'no'}{server.public ? '' : ' (not on the dashboard)'}</dd>
              {#if server.public}
                <dt>public page</dt>
                <dd><a href="/server/{server.id}">/server/{server.id}</a></dd>
              {/if}
            </dl>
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
        </div>
      </div>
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
  <EmptyState title="Not found" href="/admin/servers" linkText="Back to the servers">There is no such servers page.</EmptyState>
{/if}
