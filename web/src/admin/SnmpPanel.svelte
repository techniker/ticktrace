<script lang="ts">
  // The SNMP block of one server. The credentials are write-only: the
  // server only says whether one is stored ("set" / "not set"), the fields
  // start empty every time, an empty field keeps the stored value, and what
  // was typed is dropped from this component as soon as it is sent.
  import { untrack } from 'svelte';
  import { ApiError } from './client';
  import Confirm from './Confirm.svelte';
  import Field from './Field.svelte';
  import { SNMP_PROFILES, V3_AUTH_PROTOS, V3_PRIV_PROTOS, fieldErrors, showTime, snmpBody, snmpForm, unplaced, type Server } from './manage';
  import { errorText, session } from './session.svelte';

  let {
    server,
    onchanged,
    onreload,
  }: {
    server: Server;
    onchanged: (s: Server) => void;
    /** Asked for after someone else changed the server: load it again and start the forms over. */
    onreload?: () => void;
  } = $props();

  let form = $state(snmpForm(untrack(() => server.snmp)));
  let errors = $state<Record<string, string>>({});
  let error = $state<string | null>(null);
  let note = $state<string | null>(null);
  let busy = $state(false);
  // Someone else changed the server since it was loaded: nothing was saved.
  let stale = $state(false);
  let removing = $state(false);
  let removeError = $state<string | null>(null);

  const view = $derived(server.snmp);
  const stored = (state: string | undefined) => (state === 'set' ? 'A value is stored. Leave empty to keep it.' : 'No value is stored.');

  function forgetSecrets() {
    form.community = form.v3AuthPass = form.v3PrivPass = '';
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    const built = snmpBody(form);
    error = note = null;
    if (!built.ok) {
      errors = built.errors;
      return;
    }
    errors = {};
    busy = true;
    // The typed credentials are in the request now; nothing keeps them here.
    forgetSecrets();
    try {
      // Like a server update, this names the version of the server it was based on.
      const saved = await session.api.request<Server>('PUT', `servers/${server.id}/snmp`, { ...built.body, server_version: server.version });
      form = snmpForm(saved.snmp);
      note = 'SNMP settings saved.';
      onchanged(saved);
    } catch (err) {
      errors = fieldErrors(err, 'snmp.');
      if (err instanceof ApiError && err.code === 'version_mismatch') stale = true;
      else
        error =
          err instanceof ApiError && err.kind === 'validation' && Object.keys(errors).length > 0
          ? unplaced(errors, ['version', 'port', 'profile', 'interval_s', 'community', 'v3_user', 'v3_auth_proto', 'v3_priv_proto', 'v3_auth_pass', 'v3_priv_pass'])
          : errorText(err);
    } finally {
      busy = false;
    }
  }

  async function remove() {
    busy = true;
    removeError = null;
    try {
      const saved = await session.api.request<Server>('DELETE', `servers/${server.id}/snmp`);
      removing = false;
      form = snmpForm(null);
      errors = {};
      error = null;
      note = 'SNMP removed: settings and credentials are deleted.';
      onchanged(saved);
    } catch (err) {
      removeError = errorText(err);
    } finally {
      busy = false;
    }
  }
</script>

<dl class="adm-facts" data-testid="snmp-state">
  <dt>SNMP</dt>
  <dd data-testid="snmp-configured">{view ? `Set (v${view.version}, ${view.enabled ? 'polling on' : 'polling off'})` : 'Not set'}</dd>
  {#if view}
    {#if view.version === '2c'}
      <dt>Community</dt>
      <dd data-testid="snmp-community-state">{view.community}</dd>
    {:else}
      <dt>Authentication passphrase</dt>
      <dd data-testid="snmp-auth-state">{view.v3_auth_pass}</dd>
      <dt>Privacy passphrase</dt>
      <dd data-testid="snmp-priv-state">{view.v3_priv_pass}</dd>
    {/if}
    <dt>Detected profile</dt>
    <dd>{view.detected_profile || '–'}</dd>
    <dt>Last successful poll</dt>
    <dd>{view.last_ok ? showTime(view.last_ok) : 'never'}</dd>
    {#if view.last_error}
      <dt>Last error</dt>
      <dd>{view.last_error} ({showTime(view.last_error_at)})</dd>
    {/if}
  {/if}
</dl>

{#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="snmp-note">{note}</p>{/if}
{#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="snmp-error">{error}</p>{/if}
{#if stale}
  <div class="adm-msg" data-kind="error" role="alert" data-testid="snmp-stale">
    <p>This server was changed by someone else. Reload and try again.</p>
    <div class="adm-actions">
      <button class="adm-btn" data-kind="plain" type="button" onclick={() => onreload?.()} data-testid="snmp-reload">Reload</button>
    </div>
  </div>
{/if}

<form class="adm-form" data-wide method="post" onsubmit={save} data-testid="snmp-form" autocomplete="off" novalidate>
  <div class="adm-checks">
    <label class="adm-check"><input type="checkbox" bind:checked={form.enabled} /> Poll this device</label>
    <label class="adm-check"><input type="checkbox" bind:checked={form.showPosition} /> Show its position publicly</label>
    <label class="adm-check"><input type="checkbox" bind:checked={form.showIdentifiers} /> Show serial number and firmware publicly</label>
  </div>
  <div class="adm-cols">
    <Field id="snmp-version" label="Version" error={errors.version}>
      {#snippet children(a)}
        <select {...a} bind:value={form.version}>
          <option value="2c">v2c</option>
          <option value="3">v3 (authentication and privacy)</option>
        </select>
      {/snippet}
    </Field>
    <Field id="snmp-port" label="SNMP port" error={errors.port}>
      {#snippet children(a)}<input {...a} type="text" inputmode="numeric" bind:value={form.port} />{/snippet}
    </Field>
    <Field id="snmp-profile" label="Device profile" error={errors.profile}>
      {#snippet children(a)}
        <select {...a} bind:value={form.profile}>
          {#each SNMP_PROFILES as p (p)}<option value={p}>{p === 'auto' ? 'auto (detect)' : p}</option>{/each}
        </select>
      {/snippet}
    </Field>
    <Field id="snmp-interval" label="Poll interval (s)" error={errors.interval_s} hint="10 to 600.">
      {#snippet children(a)}<input {...a} type="text" inputmode="numeric" bind:value={form.interval} />{/snippet}
    </Field>
  </div>

  {#if form.version === '2c'}
    <Field
      id="snmp-community"
      label="Community"
      error={errors.community}
      hint="{view?.version === '2c' ? stored(view.community) : 'No value is stored.'} At least 4 characters. Never shown again."
    >
      {#snippet children(a)}<input {...a} type="password" name="snmp-community" autocomplete="off" bind:value={form.community} />{/snippet}
    </Field>
  {:else}
    <div class="adm-cols">
      <Field id="snmp-v3-user" label="User name" error={errors.v3_user}>
        {#snippet children(a)}<input {...a} type="text" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={form.v3User} />{/snippet}
      </Field>
      <Field id="snmp-v3-auth-proto" label="Authentication" error={errors.v3_auth_proto}>
        {#snippet children(a)}
          <select {...a} bind:value={form.v3AuthProto}>
            {#each V3_AUTH_PROTOS as p (p)}<option value={p}>{p}</option>{/each}
          </select>
        {/snippet}
      </Field>
      <Field id="snmp-v3-priv-proto" label="Privacy" error={errors.v3_priv_proto}>
        {#snippet children(a)}
          <select {...a} bind:value={form.v3PrivProto}>
            {#each V3_PRIV_PROTOS as p (p)}<option value={p}>{p}</option>{/each}
          </select>
        {/snippet}
      </Field>
    </div>
    <div class="adm-cols">
      <Field
        id="snmp-v3-auth-pass"
        label="Authentication passphrase"
        error={errors.v3_auth_pass}
        hint="{view?.version === '3' ? stored(view.v3_auth_pass) : 'No value is stored.'} At least 8 characters."
      >
        {#snippet children(a)}<input {...a} type="password" name="snmp-auth" autocomplete="off" bind:value={form.v3AuthPass} />{/snippet}
      </Field>
      <Field
        id="snmp-v3-priv-pass"
        label="Privacy passphrase"
        error={errors.v3_priv_pass}
        hint="{view?.version === '3' ? stored(view.v3_priv_pass) : 'No value is stored.'} At least 8 characters."
      >
        {#snippet children(a)}<input {...a} type="password" name="snmp-priv" autocomplete="off" bind:value={form.v3PrivPass} />{/snippet}
      </Field>
    </div>
  {/if}

  <div class="adm-actions">
    <button class="adm-btn" type="submit" disabled={busy || stale}>{busy ? 'Saving…' : view ? 'Save SNMP settings' : 'Set up SNMP'}</button>
    {#if view}
      <button class="adm-btn" data-kind="danger" type="button" disabled={busy} onclick={() => ((removing = true), (removeError = null))} data-testid="snmp-remove">
        Remove SNMP
      </button>
    {/if}
  </div>
</form>

<Confirm
  open={removing}
  title="Remove SNMP from this server?"
  confirmLabel="Remove SNMP"
  danger
  {busy}
  error={removeError}
  onconfirm={remove}
  oncancel={() => (removing = false)}
>
  <p>The SNMP settings and the stored credentials of {server.label} are deleted. The collected SNMP data stays.</p>
</Confirm>
