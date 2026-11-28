<script lang="ts">
  // The device API (meinbergOS REST) block of one server. The password is
  // write-only like the SNMP credentials: the server only says whether one
  // is stored, the field starts empty, an empty field keeps the stored
  // value, and what was typed is dropped once it is sent. "Test now" reads
  // the device once with the stored settings and shows the certificate it
  // presented; an untrusted certificate (self-signed, as on a microSync) is
  // accepted only by pinning its fingerprint after the administrator has
  // compared it with the one the device shows.
  import { onMount } from 'svelte';
  import { ApiError } from './client';
  import Confirm from './Confirm.svelte';
  import Field from './Field.svelte';
  import {
    apiBody,
    apiForm,
    apiStatusText,
    fieldErrors,
    fingerprintText,
    showTime,
    unplaced,
    type DeviceApiTest,
    type DeviceApiView,
    type Server,
  } from './manage';
  import { errorText, session } from './session.svelte';

  let { server, onreload }: { server: Server; onreload?: () => void } = $props();

  let view = $state<DeviceApiView | null>(null);
  let loaded = $state(false);
  let loadError = $state<string | null>(null);
  let form = $state(apiForm(null));
  let errors = $state<Record<string, string>>({});
  let error = $state<string | null>(null);
  let note = $state<string | null>(null);
  let busy = $state(false);
  let stale = $state(false);
  let removing = $state(false);
  let removeError = $state<string | null>(null);
  let test = $state<DeviceApiTest | null>(null);
  let testError = $state<string | null>(null);
  let testing = $state(false);
  let pinning = $state<string | null>(null);
  let pinError = $state<string | null>(null);

  async function load() {
    try {
      const r = await session.api.get<{ api: DeviceApiView | null }>(`servers/${server.id}/api`);
      view = r.api;
      form = apiForm(r.api);
      loadError = null;
    } catch (err) {
      loadError = errorText(err);
    } finally {
      loaded = true;
    }
  }
  onMount(load);

  async function put(body: Record<string, unknown>, done: string) {
    // Like a server update, this names the version of the server it was based on.
    const r = await session.api.request<{ api: DeviceApiView }>('PUT', `servers/${server.id}/api`, {
      ...body,
      server_version: server.version,
    });
    view = r.api;
    form = apiForm(r.api);
    note = done;
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    const built = apiBody(form);
    error = note = null;
    if (!built.ok) {
      errors = built.errors;
      return;
    }
    errors = {};
    busy = true;
    form.password = ''; // the typed password is in the request now; nothing keeps it here
    try {
      await put(built.body, 'Device API settings saved.');
    } catch (err) {
      errors = fieldErrors(err, 'api.');
      if (err instanceof ApiError && err.code === 'version_mismatch') stale = true;
      else
        error =
          err instanceof ApiError && err.kind === 'validation' && Object.keys(errors).length > 0
            ? unplaced(errors, ['base_url', 'username', 'password', 'interval_s', 'tls_pin_sha256'])
            : errorText(err);
    } finally {
      busy = false;
    }
  }

  async function runTest() {
    if (testing) return;
    testing = true;
    testError = null;
    test = null;
    try {
      test = await session.api.post<DeviceApiTest>(`servers/${server.id}/api/test`, undefined, { timeoutMs: 90_000 });
      await load();
    } catch (err) {
      testError = errorText(err);
    } finally {
      testing = false;
    }
  }

  /** Pins (or with "" removes the pin of) the device certificate; the rest of the block stays as stored. */
  async function setPin(pin: string) {
    if (!view) return;
    busy = true;
    pinError = null;
    try {
      await put(
        {
          enabled: view.enabled,
          base_url: view.base_url,
          username: view.username,
          interval_s: view.interval_s,
          tls_pin_sha256: pin,
        },
        pin ? 'Certificate pinned: only this certificate is accepted from now on. Test again to read the device.' : 'Pin removed: the certificate is verified against the system roots again.',
      );
      pinning = null;
      test = null;
    } catch (err) {
      pinError = errorText(err);
      if (err instanceof ApiError && err.code === 'version_mismatch') stale = true;
    } finally {
      busy = false;
    }
  }

  async function remove() {
    busy = true;
    removeError = null;
    try {
      await session.api.request('DELETE', `servers/${server.id}/api`);
      removing = false;
      view = null;
      form = apiForm(null);
      test = null;
      errors = {};
      error = null;
      note = 'Device API removed: settings and password are deleted.';
    } catch (err) {
      removeError = errorText(err);
    } finally {
      busy = false;
    }
  }

  const canPin = $derived(
    !!test && !!view && !!test.tls.fingerprint_sha256 && (!test.tls.chain_verified || test.tls.pinned) && !(test.tls.pinned && test.tls.pin_matches),
  );
  const snapText = $derived(test?.snapshot ? JSON.stringify(test.snapshot, null, 2) : '');
</script>

<p class="adm-muted">
  Optional second data source for Meinberg devices with meinbergOS 2026.07 or newer (for example a microSync): the
  receiver, antenna, satellites with their positions, power supplies and CPU/RAM over the device's REST API. Only
  state is read; use an account on the device that may read state and nothing else. API errors never change the
  server's NTP status.
</p>

{#if loadError}<p class="adm-msg" data-kind="error" role="alert">{loadError}</p>{/if}

{#if loaded}
  <dl class="adm-facts" data-testid="api-state">
    <dt>Device API</dt>
    <dd data-testid="api-configured">{view ? `Set (${view.enabled ? 'polling on' : 'polling off'})` : 'Not set'}</dd>
    {#if view}
      <dt>Status</dt>
      <dd data-testid="api-status" data-status={view.status}>
        {apiStatusText(view)}{view.last_ok ? ` (last OK ${showTime(view.last_ok)})` : ''}
      </dd>
      {#if view.last_error}
        <dt>Last error</dt>
        <dd>{view.last_error} ({showTime(view.last_error_at)})</dd>
      {/if}
      <dt>Password</dt>
      <dd data-testid="api-password-state">{view.password}</dd>
      <dt>Certificate</dt>
      <dd data-testid="api-pin">
        {#if view.tls_pin_sha256}
          pinned, SHA-256 <code class="fp">{fingerprintText(view.tls_pin_sha256)}</code>
          <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={() => setPin('')} data-testid="api-unpin">Remove pin</button>
        {:else}
          verified against the system roots and the host name
        {/if}
      </dd>
      <dt>Position, identifiers</dt>
      <dd>
        position {view.public_position ? 'public' : 'private'}, serial numbers and firmware {view.public_identifiers ? 'public' : 'private'}
        <span class="adm-muted">(the SNMP settings' flags)</span>
      </dd>
    {/if}
  </dl>

  {#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="api-note">{note}</p>{/if}
  {#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="api-error">{error}</p>{/if}
  {#if stale}
    <div class="adm-msg" data-kind="error" role="alert" data-testid="api-stale">
      <p>This server was changed by someone else. Reload and try again.</p>
      <div class="adm-actions">
        <button class="adm-btn" data-kind="plain" type="button" onclick={() => onreload?.()}>Reload</button>
      </div>
    </div>
  {/if}

  <form class="adm-form" data-wide method="post" onsubmit={save} data-testid="api-form" autocomplete="off" novalidate>
    <div class="adm-checks">
      <label class="adm-check"><input type="checkbox" bind:checked={form.enabled} /> Poll the device API</label>
    </div>
    <div class="adm-cols">
      <Field id="api-base-url" label="Base URL" error={errors.base_url} hint="Empty: https://{server.host}. http:// only if the device has no HTTPS.">
        {#snippet children(a)}<input {...a} type="text" inputmode="url" autocapitalize="none" spellcheck="false" placeholder="https://{server.host}" bind:value={form.baseUrl} />{/snippet}
      </Field>
      <Field id="api-username" label="User name" error={errors.username}>
        {#snippet children(a)}<input {...a} type="text" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={form.username} />{/snippet}
      </Field>
      <Field id="api-interval" label="Poll interval (s)" error={errors.interval_s} hint="10 to 600.">
        {#snippet children(a)}<input {...a} type="text" inputmode="numeric" bind:value={form.interval} />{/snippet}
      </Field>
    </div>
    <Field
      id="api-password"
      label="Password"
      error={errors.password}
      hint="{view?.password === 'set' ? 'A value is stored. Leave empty to keep it (same base URL only).' : 'No value is stored.'} Never shown again."
    >
      {#snippet children(a)}<input {...a} type="password" name="api-password" autocomplete="off" bind:value={form.password} />{/snippet}
    </Field>
    <fieldset class="groups">
      <legend>Shown publicly</legend>
      <div class="adm-checks">
        <label class="adm-check"><input type="checkbox" bind:checked={form.publicReceiver} data-testid="api-public-receiver" /> Receiver and satellites</label>
        <label class="adm-check"><input type="checkbox" bind:checked={form.publicAntenna} data-testid="api-public-antenna" /> Antenna</label>
        <label class="adm-check"><input type="checkbox" bind:checked={form.publicSystem} data-testid="api-public-system" /> System (CPU, RAM, power supplies)</label>
        <label class="adm-check"><input type="checkbox" bind:checked={form.publicSkyplot} data-testid="api-public-skyplot" /> Skyplot (satellite positions and C/N0)</label>
        <label class="adm-check"><input type="checkbox" bind:checked={form.publicSignalEnv} data-testid="api-public-signal-env" /> Signal environment (interference, multipath and spoofing indicators, sky map)</label>
      </div>
      <p class="adm-muted">
        A private group is left out of the public API, not only hidden on the page. The skyplot shows where the
        satellites are seen at a known time, which tells roughly where the antenna is: keep it private if the position
        must stay private. The signal environment shows where the sky is obstructed around the antenna and when
        interference was suspected.
      </p>
    </fieldset>
    <div class="adm-actions">
      <button class="adm-btn" type="submit" disabled={busy || stale} data-testid="api-save">{busy ? 'Saving…' : view ? 'Save device API settings' : 'Set up device API'}</button>
      {#if view}
        <button class="adm-btn" data-kind="plain" type="button" disabled={testing} onclick={runTest} data-testid="api-test">{testing ? 'Testing…' : 'Test now'}</button>
        <button class="adm-btn" data-kind="danger" type="button" disabled={busy} onclick={() => ((removing = true), (removeError = null))} data-testid="api-remove">Remove device API</button>
      {/if}
    </div>
  </form>

  {#if testError}<p class="adm-msg" data-kind="error" role="alert" data-testid="api-test-error">{testError}</p>{/if}
  {#if test}
    <div class="result" data-testid="api-test-result">
      {#if test.ok}
        <p class="adm-msg" data-kind="ok" role="status" data-testid="api-test-ok">The device answered; nothing was stored.</p>
      {:else}
        <p class="adm-msg" data-kind="error" role="alert" data-testid="api-test-failed">{test.error_kind}: {test.error}</p>
      {/if}
      {#each test.partial as p (p)}<p class="adm-msg" data-kind="warn" role="status">{p}</p>{/each}
      {#if test.history}
        <p class="adm-muted" data-testid="api-test-history">
          {#if test.history.available}
            Sky history: {test.history.files} {test.history.files === 1 ? 'file' : 'files'} on the device; it fills the gaps between polls.
          {:else}
            Sky history: not available{test.history.note ? ` (${test.history.note})` : ''}. The signal environment uses the polls only.
          {/if}
        </p>
      {/if}
      {#if test.tls.fingerprint_sha256}
        <dl class="adm-facts">
          <dt>Certificate SHA-256</dt>
          <dd><code class="fp" data-testid="api-test-fp">{fingerprintText(test.tls.fingerprint_sha256)}</code></dd>
          {#if test.tls.subject}<dt>Subject</dt><dd>{test.tls.subject}</dd>{/if}
          {#if test.tls.not_after}<dt>Valid until</dt><dd>{showTime(test.tls.not_after)}</dd>{/if}
          <dt>Trusted by the system roots</dt>
          <dd>{test.tls.chain_verified ? 'yes' : `no${test.tls.chain_error ? ` (${test.tls.chain_error})` : ''}`}</dd>
          {#if test.tls.pinned}<dt>Matches the pin</dt><dd data-testid="api-test-pin-match">{test.tls.pin_matches ? 'yes' : 'no'}</dd>{/if}
        </dl>
        {#if canPin}
          <div class="adm-actions">
            <button class="adm-btn" type="button" disabled={busy} onclick={() => ((pinning = test?.tls.fingerprint_sha256 ?? null), (pinError = null))} data-testid="api-pin-this">
              Trust this certificate…
            </button>
          </div>
        {/if}
      {/if}
      {#if snapText}
        <details>
          <summary>Decoded data</summary>
          <pre class="snap" data-testid="api-test-snapshot">{snapText}</pre>
        </details>
      {/if}
    </div>
  {/if}
{/if}

<Confirm
  open={pinning !== null}
  title="Trust this certificate?"
  confirmLabel="Pin certificate"
  {busy}
  error={pinError}
  onconfirm={() => setPin(pinning ?? '')}
  oncancel={() => (pinning = null)}
>
  <p>Compare this fingerprint with the one the device shows for its HTTPS certificate (in its web interface, or on its console):</p>
  <p><code class="fp" data-testid="api-pin-confirm-fp">{fingerprintText(pinning ?? '')}</code></p>
  <p>From then on only this certificate is accepted; if the device gets a new one, the API stops until you test and pin again.</p>
</Confirm>

<Confirm
  open={removing}
  title="Remove the device API from this server?"
  confirmLabel="Remove device API"
  danger
  {busy}
  error={removeError}
  onconfirm={remove}
  oncancel={() => (removing = false)}
>
  <p>The device API settings and the stored password of {server.label} are deleted. The collected data stays.</p>
</Confirm>

<style>
  .fp {
    overflow-wrap: anywhere;
    font-size: 0.85em;
  }
  .groups {
    border: 1px solid var(--rule);
    padding: 0.5rem 0.75rem;
    margin: 0;
  }
  .result {
    margin-top: 0.75rem;
  }
  .snap {
    max-height: 24rem;
    overflow: auto;
    font-size: 0.8em;
  }
</style>
