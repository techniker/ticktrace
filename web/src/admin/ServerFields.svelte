<script lang="ts">
  // The fields of a server, for creating one (server = null) and for
  // editing. Saving sends every field; the server validates and its message
  // is shown at the field it names.
  import { untrack } from 'svelte';
  import { ApiError } from './client';
  import Field from './Field.svelte';
  import { INTERVALS, MIN_POLITE_INTERVAL_S, fieldErrors, impoliteInterval, serverBody, serverForm, unplaced, type Server } from './manage';
  import { errorText, session } from './session.svelte';
  import { DURATION_UNITS } from './units';

  let {
    server,
    onsaved,
    onreload,
  }: {
    server: Server | null;
    onsaved: (s: Server) => void;
    /** Asked for after someone else changed the server: load it again and start the form over. */
    onreload?: () => void;
  } = $props();

  // The fields that have a place in the form; a message about any other
  // field (the version) goes to the general error.
  const PLACED = ['host', 'port', 'label', 'description', 'reference', 'interval_s', 'limits.offset_ns', 'limits.root_dist_ns', 'limits.delay_ns', 'limits.temp_c'];

  // The form starts from the stored record and is the user's from then on.
  let form = $state(serverForm(untrack(() => server)));
  let errors = $state<Record<string, string>>({});
  let error = $state<string | null>(null);
  let busy = $state(false);
  // Someone else changed the server since it was loaded: nothing was saved.
  let stale = $state(false);

  const hasSnmp = $derived(server?.snmp != null);
  const moves = $derived(
    server !== null && (form.host.trim().toLowerCase() !== server.host.toLowerCase() || form.port.trim() !== String(server.port)),
  );

  async function save(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    const built = serverBody(form);
    error = null;
    if (!built.ok) {
      errors = built.errors;
      return;
    }
    errors = {};
    busy = true;
    try {
      // An update names the version it was based on; the server refuses it
      // when the record has changed since (409 version_mismatch).
      const saved = server
        ? await session.api.request<Server>('PATCH', `servers/${server.id}`, { ...built.body, version: server.version })
        : await session.api.post<Server>('servers', built.body);
      form = serverForm(saved);
      onsaved(saved);
    } catch (err) {
      errors = fieldErrors(err);
      if (err instanceof ApiError && err.code === 'version_mismatch') stale = true;
      // A validation message is shown at its field; anything else here.
      else if (err instanceof ApiError && err.kind === 'validation' && Object.keys(errors).length > 0) error = unplaced(errors, PLACED);
      else error = errorText(err);
    } finally {
      busy = false;
    }
  }

  const LIMITS = [
    { key: 'offset', field: 'limits.offset_ns', label: 'Offset limit', hint: 'Largest acceptable |offset|. At most 1 h.' },
    { key: 'rootDist', field: 'limits.root_dist_ns', label: 'Root distance limit', hint: 'At most 16 s.' },
    { key: 'delay', field: 'limits.delay_ns', label: 'Delay limit', hint: 'Largest acceptable round trip. At most 16 s.' },
  ] as const;
</script>

<form class="adm-form" data-wide method="post" onsubmit={save} data-testid="server-form" novalidate>
  {#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="server-form-error">{error}</p>{/if}
  {#if stale}
    <div class="adm-msg" data-kind="error" role="alert" data-testid="server-stale">
      <p>This server was changed by someone else. Reload and try again.</p>
      <div class="adm-actions">
        <button class="adm-btn" data-kind="plain" type="button" onclick={() => onreload?.()} data-testid="server-reload">Reload</button>
      </div>
    </div>
  {/if}
  <div class="adm-cols">
    <Field id="srv-host" label="Host" error={errors.host} hint="DNS name or IP address, without scheme or port.">
      {#snippet children(a)}
        <input {...a} type="text" name="host" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={form.host} />
      {/snippet}
    </Field>
    <Field id="srv-port" label="NTP port" error={errors.port}>
      {#snippet children(a)}<input {...a} type="text" inputmode="numeric" name="port" autocomplete="off" bind:value={form.port} />{/snippet}
    </Field>
  </div>
  {#if moves && hasSnmp}
    <p class="adm-msg" data-kind="warn" role="status" data-testid="server-move-warning">
      Saving a new host or port removes the stored SNMP credentials of this server and turns its SNMP polling off: they
      were entered for the old address.
    </p>
  {/if}
  <Field id="srv-label" label="Label" error={errors.label} hint="The name on the dashboard.">
    {#snippet children(a)}<input {...a} type="text" name="label" autocomplete="off" bind:value={form.label} />{/snippet}
  </Field>
  <Field id="srv-description" label="Description" error={errors.description}>
    {#snippet children(a)}<textarea {...a} name="description" rows="3" bind:value={form.description}></textarea>{/snippet}
  </Field>
  <div class="adm-checks">
    <label class="adm-check"><input type="checkbox" bind:checked={form.enabled} /> Measure this server</label>
    <label class="adm-check"><input type="checkbox" bind:checked={form.public} data-testid="srv-public" /> Show on the public dashboard</label>
    <label class="adm-check"><input type="checkbox" bind:checked={form.reference} /> Reference for comparison</label>
  </div>
  {#if errors.reference}<p class="adm-field-error" role="alert">{errors.reference}</p>{/if}
  <Field
    id="srv-interval"
    label="Measurement interval"
    error={errors.interval_s}
    hint="Below 64 s the server is measured several times per 64 s epoch; comparisons use the sample with the smallest delay in each epoch."
  >
    {#snippet children(a)}
      <select {...a} name="interval" bind:value={form.interval} data-testid="srv-interval">
        {#each INTERVALS as i (i)}<option value={String(i)}>{i} s</option>{/each}
      </select>
    {/snippet}
  </Field>
  {#if impoliteInterval(form.interval)}
    <p class="adm-msg" data-kind="warn" role="status" data-testid="srv-interval-warning">
      Only for servers you operate. An interval below {MIN_POLITE_INTERVAL_S} s sends a request every few seconds: public
      servers rate-limit such clients (kiss-o'-death RATE) and treat it as abuse. 16 s is the shortest poll interval NTP
      itself defines (RFC 5905, MINPOLL); for public servers keep 64 s or more, and never shorten the interval on pool
      servers.
    </p>
  {/if}

  <fieldset class="adm-group">
    <legend>Operator limits. Empty means no limit; a value beyond a limit marks the server on the dashboard.</legend>
    <div class="adm-cols">
      {#each LIMITS as l (l.key)}
        <Field id="srv-{l.key}" label={l.label} error={errors[l.field]} hint={l.hint}>
          {#snippet children(a)}
            <div class="adm-with-unit">
              <input {...a} type="text" inputmode="decimal" autocomplete="off" bind:value={form.limits[l.key].value} />
              <select class="adm-select" aria-label="{l.label} unit" bind:value={form.limits[l.key].unit} data-testid="srv-{l.key}-unit">
                {#each DURATION_UNITS as u (u)}<option value={u}>{u}</option>{/each}
              </select>
            </div>
          {/snippet}
        </Field>
      {/each}
      <Field id="srv-temp" label="Temperature limit (°C)" error={errors['limits.temp_c']} hint="Whole degrees, −55 to 150. Needs SNMP.">
        {#snippet children(a)}<input {...a} type="text" inputmode="numeric" autocomplete="off" bind:value={form.limits.temp} />{/snippet}
      </Field>
    </div>
  </fieldset>

  <div class="adm-actions">
    <button class="adm-btn" type="submit" disabled={busy || stale}>{busy ? 'Saving…' : server ? 'Save server' : 'Add server'}</button>
    {#if !server}<a href="/admin/servers">Cancel</a>{/if}
  </div>
</form>
