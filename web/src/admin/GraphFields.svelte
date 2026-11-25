<script lang="ts">
  // The fields of a graph definition, for creating one (graph = null) and
  // for editing. The server decides what a definition may be; its message is
  // shown at the field it names. The slug is set here only for a new graph:
  // an existing one is renamed in its own panel, because that breaks embeds.
  import { untrack } from 'svelte';
  import { ApiError } from './client';
  import Field from './Field.svelte';
  import { graphBody, graphForm, pickerKind, selectServer, serverTags, typeHint, typeLabel, type Graph } from './graphs';
  import { fieldErrors, unplaced, type Server } from './manage';
  import { errorText, session } from './session.svelte';

  let {
    graph,
    servers,
    types,
    ranges,
    onsaved,
    onreload,
  }: {
    graph: Graph | null;
    servers: Server[];
    types: string[];
    ranges: string[];
    onsaved: (g: Graph) => void;
    /** Asked for after someone else changed the graph: load it again and start the form over. */
    onreload?: () => void;
  } = $props();

  // The fields that have a place in the form; a message about any other
  // field (the version) goes to the general error.
  const PLACED = ['slug', 'type', 'server_ids', 'default_range', 'title'];

  // The form starts from the stored definition and is the user's from then on.
  let form = $state(graphForm(untrack(() => graph)));
  let errors = $state<Record<string, string>>({});
  let error = $state<string | null>(null);
  let busy = $state(false);
  // Someone else changed the graph since it was loaded: nothing was saved.
  let stale = $state(false);

  const one = $derived(pickerKind(form.type) === 'one');
  // Servers the definition names that no longer exist stay visible, so they can be unticked.
  const unknown = $derived(form.serverIds.filter((id) => !servers.some((s) => s.id === id)));

  function setType(t: string) {
    form.type = t;
    // A one-server type keeps the first of several.
    if (pickerKind(t) === 'one' && form.serverIds.length > 1) form.serverIds = form.serverIds.slice(0, 1);
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    error = null;
    errors = {};
    busy = true;
    try {
      // An update names the version it was based on; the server refuses it
      // when the definition has changed since (409 version_mismatch).
      const saved = graph
        ? await session.api.request<Graph>('PATCH', `graphs/${graph.slug}`, { ...graphBody(form, false), version: graph.version })
        : await session.api.post<Graph>('graphs', graphBody(form, true));
      form = graphForm(saved);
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
</script>

<form class="adm-form" data-wide method="post" onsubmit={save} data-testid="graph-form" novalidate>
  {#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="graph-form-error">{error}</p>{/if}
  {#if stale}
    <div class="adm-msg" data-kind="error" role="alert" data-testid="graph-stale">
      <p>This graph was changed by someone else. Reload and try again.</p>
      <div class="adm-actions">
        <button class="adm-btn" data-kind="plain" type="button" onclick={() => onreload?.()} data-testid="graph-reload">Reload</button>
      </div>
    </div>
  {/if}
  {#if !graph}
    <Field
      id="gr-slug"
      label="Slug"
      error={errors.slug}
      hint="The name in the address: /graph/<slug>.png. Lower-case letters, digits and hyphens, at most 64."
    >
      {#snippet children(a)}
        <input {...a} type="text" name="slug" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={form.slug} />
      {/snippet}
    </Field>
  {/if}
  <div class="adm-cols">
    <Field id="gr-type" label="Type" error={errors.type} hint={typeHint(form.type)}>
      {#snippet children(a)}
        <select {...a} name="type" value={form.type} onchange={(e) => setType(e.currentTarget.value)}>
          {#each types as t (t)}<option value={t}>{typeLabel(t)}</option>{/each}
        </select>
      {/snippet}
    </Field>
    <Field id="gr-range" label="Default range" error={errors.default_range} hint="Used when the address names no range.">
      {#snippet children(a)}
        <select {...a} name="range" bind:value={form.range}>
          {#each ranges as r (r)}<option value={r}>{r}</option>{/each}
        </select>
      {/snippet}
    </Field>
  </div>
  <Field id="gr-title" label="Title" error={errors.title} hint="Drawn into the image and shown in the gallery. May be empty.">
    {#snippet children(a)}<input {...a} type="text" name="title" autocomplete="off" bind:value={form.title} />{/snippet}
  </Field>

  <fieldset
    class="adm-group"
    aria-describedby={errors.server_ids ? 'gr-servers-error' : undefined}
    data-testid="graph-servers"
  >
    <legend>
      {one ? 'Server (exactly one).' : 'Servers (one or more, at most 16).'} Only servers shown on the public dashboard are drawn.
    </legend>
    {#if servers.length === 0}
      <p class="adm-muted">No server yet. <a href="/admin/servers/new">Add one</a> first.</p>
    {/if}
    <div class="adm-checks">
      {#each servers as s (s.id)}
        <label class="adm-check">
          <input
            type={one ? 'radio' : 'checkbox'}
            name="gr-server"
            value={s.id}
            checked={form.serverIds.includes(s.id)}
            onchange={(e) => (form.serverIds = selectServer(form.type, form.serverIds, s.id, e.currentTarget.checked))}
            data-testid="graph-server-{s.id}"
          />
          {s.label}
          <span class="adm-muted">{s.host}</span>
          {#each serverTags(form.type, s) as tag (tag)}<span class="adm-tag" data-kind="warn">{tag}</span>{/each}
          {#if !s.public}<span class="adm-tag">not public: left out of the image</span>{/if}
        </label>
      {/each}
      {#each unknown as id (id)}
        <label class="adm-check">
          <input type="checkbox" checked onchange={() => (form.serverIds = form.serverIds.filter((x) => x !== id))} />
          Server {id} <span class="adm-tag" data-kind="bad">deleted</span>
        </label>
      {/each}
    </div>
    {#if errors.server_ids}
      <p class="adm-field-error" id="gr-servers-error" role="alert" data-testid="gr-servers-error">{errors.server_ids}</p>
    {/if}
  </fieldset>

  <div class="adm-checks">
    <label class="adm-check">
      <input type="checkbox" bind:checked={form.public} data-testid="gr-public" />
      Public: serve the image without sign-in and list it in the gallery
    </label>
  </div>

  <div class="adm-actions">
    <button class="adm-btn" type="submit" disabled={busy || stale}>{busy ? 'Saving…' : graph ? 'Save graph' : 'Add graph'}</button>
    {#if !graph}<a href="/admin/graphs">Cancel</a>{/if}
  </div>
</form>
