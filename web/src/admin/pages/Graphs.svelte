<script lang="ts">
  import EmptyState from '../../lib/ui/EmptyState.svelte';
  // Graphs: the definitions behind the embeddable PNGs. The list
  // (/admin/graphs), a new one (/admin/graphs/new) and one definition with
  // its preview, embed snippet, rename and removal (/admin/graphs/<slug>).
  // The preview is the admin-only image (/api/admin/graphs/<slug>/preview.png),
  // so a graph that is not public can be looked at before it is published.
  import { COPY_MESSAGE, copyText, imgSnippet, previewState, type CopyResult, type GraphTheme } from '../../lib/gallery';
  import type { RangeKey } from '../../lib/charts/ranges';
  import { navigate } from '../../router.svelte';
  import Confirm from '../Confirm.svelte';
  import { ApiError } from '../client';
  import Field from '../Field.svelte';
  import GraphFields from '../GraphFields.svelte';
  import { GRAPH_HEIGHT, GRAPH_WIDTH, previewPath, typeLabel, type Graph, type GraphList } from '../graphs';
  import { fieldErrors, type Server } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, session } from '../session.svelte';

  let { rest }: PageProps = $props();

  const SLUG = /^[a-z0-9-]{1,64}$/;
  // "new" is the form for a new graph, so a graph with that slug has no page
  // of its own here (the server refuses nothing; the list links elsewhere).
  const view = $derived(rest.length === 0 ? 'list' : rest.length === 1 && rest[0] === 'new' ? 'new' : rest.length === 1 && SLUG.test(rest[0]) ? 'one' : 'unknown');
  const slug = $derived(view === 'one' ? rest[0] : null);

  let list = $state<GraphList | null>(null);
  let servers = $state<Server[]>([]);
  let graph = $state<Graph | null>(null);
  let missing = $state(false);
  let error = $state<string | null>(null);
  let note = $state<string | null>(null);
  let notice = $state<string | null>(null);
  // A message for the view a save, rename or delete leads to.
  let carry: { note: string; notice?: string } | null = null;
  // Counts reloads asked for after a version conflict; the forms start over.
  let formRun = $state(0);

  let deleting = $state(false);
  let deleteError = $state<string | null>(null);
  let renaming = $state(false);
  let renameError = $state<string | null>(null);
  let newSlug = $state('');
  let slugError = $state<string | null>(null);
  let renameStale = $state(false);
  let busy = $state(false);

  let theme = $state<GraphTheme>('dark');
  let attempt = $state(0);
  let loaded = $state<string | undefined>(undefined);
  let failed = $state<string | undefined>(undefined);
  let copyResult = $state<CopyResult | undefined>(undefined);
  let snippetField = $state<HTMLTextAreaElement | undefined>(undefined);

  const origin = location.origin;
  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';
  const label = (id: number) => servers.find((s) => s.id === id)?.label ?? `server ${id} (deleted)`;

  async function loadLists() {
    const [l, s] = await Promise.all([session.api.get<GraphList>('graphs'), session.api.get<{ servers: Server[] }>('servers')]);
    list = l;
    servers = s.servers;
  }

  async function loadList() {
    error = null;
    try {
      await loadLists();
    } catch (e) {
      if (!quiet(e)) error = errorText(e);
    }
  }

  async function loadOne(s: string) {
    error = null;
    missing = false;
    graph = null;
    try {
      // The types, ranges and servers for the form, then the definition.
      if (list === null) await loadLists();
      graph = await session.api.get<Graph>(`graphs/${s}`);
      newSlug = graph.slug;
    } catch (e) {
      if (e instanceof ApiError && e.kind === 'not_found') missing = true;
      else if (!quiet(e)) error = errorText(e);
    }
  }

  async function reload() {
    if (slug === null) return;
    note = notice = null;
    renameStale = false;
    list = null;
    await loadOne(slug);
    formRun++;
  }

  $effect(() => {
    if (view === 'list' || view === 'new') void loadList();
    else if (slug !== null && graph?.slug !== slug) void loadOne(slug);
  });
  // Messages belong to the view they were written for.
  $effect(() => {
    void view;
    void slug;
    return () => {
      error = null;
      note = carry?.note ?? null;
      notice = carry?.notice ?? null;
      carry = null;
      slugError = renameError = deleteError = null;
      renameStale = false;
      copyResult = undefined;
    };
  });

  function created(g: Graph) {
    graph = g;
    newSlug = g.slug;
    carry = { note: `Graph ${g.slug} added.` };
    navigate(`/admin/graphs/${g.slug}`);
  }

  function saved(g: Graph) {
    graph = g;
    note = 'Graph saved.';
    notice = null;
  }

  async function rename() {
    if (!graph) return;
    busy = true;
    renameError = null;
    try {
      const from = graph.slug;
      const g = await session.api.post<Graph>(`graphs/${from}/rename`, { slug: newSlug.trim(), version: graph.version });
      renaming = false;
      graph = g;
      // The server's own words about the embeds of the old address.
      carry = { note: `Graph ${from} renamed to ${g.slug}.`, notice: g.warning };
      navigate(`/admin/graphs/${g.slug}`);
    } catch (e) {
      const fields = fieldErrors(e);
      renaming = false;
      if (e instanceof ApiError && e.code === 'version_mismatch') renameStale = true;
      else if (fields.slug) slugError = fields.slug;
      else slugError = errorText(e);
    } finally {
      busy = false;
    }
  }

  async function remove() {
    if (!graph) return;
    busy = true;
    deleteError = null;
    try {
      await session.api.request('DELETE', `graphs/${graph.slug}`);
      deleting = false;
      carry = { note: `Graph ${graph.slug} deleted.` };
      graph = null;
      list = null;
      navigate('/admin/graphs');
    } catch (e) {
      deleteError = errorText(e);
    } finally {
      busy = false;
    }
  }

  const snippet = $derived(
    graph
      ? imgSnippet(origin, graph as Graph & { default_range: RangeKey }, {
          range: graph.default_range as RangeKey,
          w: GRAPH_WIDTH,
          h: GRAPH_HEIGHT,
          theme,
        })
      : '',
  );

  async function copy() {
    const r = await copyText(snippet, navigator.clipboard);
    if (r === 'selected') {
      snippetField?.focus();
      snippetField?.select();
    }
    // Clear first so the same message is announced again on a second copy.
    copyResult = undefined;
    setTimeout(() => (copyResult = r), 50);
  }
</script>

{#if view === 'list'}
  <div class="adm-head">
    <h1>Graphs</h1>
    <a class="adm-btn" href="/admin/graphs/new" data-testid="graph-add">Add graph</a>
  </div>
  <p class="adm-muted">
    Graphs rendered as PNG images for embedding in other pages. A public graph is served at its address without sign-in
    and listed in the <a href="/graphs">gallery</a>; any other answers “not found” there.
  </p>
  {#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="graphs-note">{note}</p>{/if}
  {#if error}<p class="adm-msg" data-kind="error" role="alert">{error}</p>{/if}
  {#if list === null}
    {#if !error}<p class="adm-muted" role="status">Loading…</p>{/if}
  {:else if list.graphs.length === 0}
    <p class="adm-muted" data-testid="graphs-empty">No graph yet. Add the first one.</p>
  {:else}
    <div class="adm-table-wrap">
      <table class="adm-table" data-stack data-testid="graphs-table">
        <thead>
          <tr><th>Slug</th><th>Type</th><th>Title</th><th>Servers</th><th>Default range</th><th>Public</th><th>Embed address</th></tr>
        </thead>
        <tbody>
          {#each list.graphs as g (g.id)}
            <tr data-testid="graph-row-{g.slug}">
              <td data-head>
                {#if g.slug === 'new'}{g.slug}{:else}<a href="/admin/graphs/{g.slug}">{g.slug}</a>{/if}
              </td>
              <td data-label="Type">{typeLabel(g.type)}</td>
              <td class="wrap" data-label="Title">{g.title}</td>
              <td class="wrap" data-label="Servers">{g.server_ids.map(label).join(', ')}</td>
              <td data-label="Default range">{g.default_range}</td>
              <td data-label="Public">{g.public ? 'yes' : 'no'}</td>
              <td class="wrap" data-label="Embed address">
                {#if g.public}
                  <a href={g.url} target="_blank" rel="noopener">{g.url}</a>
                {:else}
                  <span class="adm-muted">{g.url}</span>
                  <span class="adm-tag" title="not served: not public">private</span><span class="sr-only"> (not served: not public)</span>
                {/if}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
{:else if view === 'new'}
  <p class="adm-crumb"><a href="/admin/graphs">Graphs</a> /</p>
  <h1>Add a graph</h1>
  {#if error}<p class="adm-msg" data-kind="error" role="alert">{error}</p>{/if}
  {#if list !== null}
    <section class="adm-panel">
      <GraphFields graph={null} {servers} types={list.types} ranges={list.ranges} onsaved={created} />
    </section>
  {:else if !error}
    <p class="adm-muted" role="status">Loading…</p>
  {/if}
{:else if view === 'one'}
  <p class="adm-crumb"><a href="/admin/graphs">Graphs</a> /</p>
  {#if missing}
    <h1>Graph not found</h1>
    <p>There is no graph with this slug (any more). It may have been renamed.</p>
  {:else if error}
    <p class="adm-msg" data-kind="error" role="alert">{error}</p>
  {:else if !graph || list === null}
    <p class="adm-muted" role="status">Loading…</p>
  {:else}
    {@const src = previewPath(graph, theme, attempt)}
    {@const state = previewState(src, loaded, failed)}
    <div class="adm-head">
      <h1 data-testid="graph-title">{graph.title || graph.slug}</h1>
      <span class="adm-muted">{graph.slug} · {typeLabel(graph.type)}</span>
      <span class="adm-tag" data-kind={graph.public ? 'ok' : undefined} data-testid="graph-visibility">{graph.public ? 'public' : 'not public'}</span>
    </div>
    {#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="graph-note">{note}</p>{/if}
    {#if notice}<p class="adm-msg" data-kind="warn" role="status" data-testid="graph-notice">{notice}</p>{/if}

    <div class="adm-split">
      <div class="adm-maincol">
    {#key `${graph.id}/${formRun}`}
      <section class="adm-panel" aria-labelledby="gr-h-fields">
        <h2 id="gr-h-fields">Definition</h2>
        <GraphFields {graph} {servers} types={list.types} ranges={list.ranges} onsaved={saved} onreload={reload} />
      </section>
    {/key}

    <section class="adm-panel" aria-labelledby="gr-h-rename">
      <h2 id="gr-h-rename">Rename</h2>
      <p class="adm-msg" data-kind="warn" role="note" data-testid="graph-rename-warning">
        The slug is the image’s address. After a rename the old address {graph.url} answers “not found” at once: every page
        that embeds it shows a broken image until its snippet is updated.
      </p>
      {#if renameStale}
        <div class="adm-msg" data-kind="error" role="alert" data-testid="graph-rename-stale">
          <p>This graph was changed by someone else. Reload and try again.</p>
          <div class="adm-actions">
            <button class="adm-btn" data-kind="plain" type="button" onclick={reload}>Reload</button>
          </div>
        </div>
      {/if}
      <form
        class="adm-form"
        method="post"
        novalidate
        onsubmit={(e) => {
          e.preventDefault();
          slugError = null;
          if (newSlug.trim() === graph?.slug) slugError = 'This is the current slug.';
          else renaming = true;
        }}
      >
        <Field id="gr-new-slug" label="New slug" error={slugError} hint="Lower-case letters, digits and hyphens, at most 64.">
          {#snippet children(a)}
            <input {...a} type="text" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={newSlug} />
          {/snippet}
        </Field>
        <div class="adm-actions">
          <button class="adm-btn" data-kind="plain" type="submit" disabled={renameStale} data-testid="graph-rename">Rename…</button>
        </div>
      </form>
    </section>

    <section class="adm-panel" aria-labelledby="gr-h-delete">
      <h2 id="gr-h-delete">Delete</h2>
      <p class="adm-muted">Removes the definition. Its address answers “not found” from then on; no measurement is deleted.</p>
      <div class="adm-actions">
        <button class="adm-btn" data-kind="danger" type="button" onclick={() => ((deleting = true), (deleteError = null))} data-testid="graph-delete">
          Delete graph
        </button>
      </div>
    </section>

      </div>
      <div class="adm-aside">
    <section class="adm-panel" aria-labelledby="gr-h-preview">
      <h2 id="gr-h-preview">Preview</h2>
      <p class="adm-muted">
        The image as saved, over its default range ({graph.default_range}), rendered for you only.
        {#if !graph.public}This graph is not public: its address answers “not found” to everyone else.{/if}
      </p>
      <div class="adm-actions" role="group" aria-label="Preview theme">
        {#each ['dark', 'light'] as const as t (t)}
          <button class="adm-btn" data-kind="plain" type="button" aria-pressed={theme === t} onclick={() => (theme = t)}>{t}</button>
        {/each}
      </div>
      <div class="preview" aria-busy={state === 'loading'} data-state={state} data-testid="graph-preview-box">
        <img
          {src}
          width={GRAPH_WIDTH}
          height={GRAPH_HEIGHT}
          alt="Preview of {graph.title || graph.slug}"
          hidden={state === 'error'}
          data-testid="graph-preview"
          onload={() => (loaded = src)}
          onerror={() => (failed = src)}
        />
        {#if state === 'loading'}
          <p class="adm-muted" role="status">Rendering…</p>
        {:else if state === 'error'}
          <p class="adm-msg" data-kind="error" role="alert" data-testid="graph-preview-error">
            The preview could not be loaded (the renderer may be busy, or your session has ended).
            <button class="adm-btn" data-kind="plain" type="button" onclick={() => attempt++}>Try again</button>
          </p>
        {/if}
      </div>
    </section>

    <section class="adm-panel" aria-labelledby="gr-h-embed">
      <h2 id="gr-h-embed">Embed</h2>
      {#if graph.public}
        <dl class="adm-facts">
          <dt>Address</dt>
          <dd><a href={graph.url} target="_blank" rel="noopener" data-testid="graph-url">{origin}{graph.url}</a></dd>
          <dt>Parameters</dt>
          <dd>range (1h, 24h, 7d, 30d, 1y), w (320–2000 px), h (200–1200 px), theme (dark, light), bands (0, 1: bands in offset and comparison graphs of several servers)</dd>
        </dl>
        <Field id="gr-snippet" label="HTML snippet" hint="Paste it into any HTML page. The image is refreshed at most once a minute.">
          {#snippet children(a)}
            <textarea {...a} readonly rows="3" spellcheck="false" data-testid="graph-snippet" bind:this={snippetField} value={snippet}></textarea>
          {/snippet}
        </Field>
        <div class="adm-actions">
          <button class="adm-btn" data-kind="plain" type="button" onclick={copy} data-testid="graph-copy">Copy</button>
          <a href="/graphs">Open the gallery</a>
        </div>
        <p class="adm-hint" aria-live="polite" data-testid="graph-copy-status">{copyResult ? COPY_MESSAGE[copyResult] : ''}</p>
      {:else}
        <p class="adm-muted" data-testid="graph-not-embeddable">
          Not public: {graph.url} answers “not found” and the graph is not in the gallery. Tick “Public” above and save to
          get an address to embed.
        </p>
      {/if}
    </section>

      </div>
    </div>

    <Confirm
      open={renaming}
      title="Rename {graph.slug} to {newSlug.trim()}?"
      confirmLabel="Rename graph"
      danger
      {busy}
      error={renameError}
      onconfirm={rename}
      oncancel={() => (renaming = false)}
    >
      <p>Embeds of {graph.url} stop working at once. The new address is /graph/{newSlug.trim()}.png.</p>
    </Confirm>
    <Confirm
      open={deleting}
      title="Delete {graph.slug}?"
      confirmLabel="Delete graph"
      danger
      {busy}
      error={deleteError}
      onconfirm={remove}
      oncancel={() => (deleting = false)}
    >
      <p>
        {#if graph.public}Every page that embeds {graph.url} shows a broken image from then on.{:else}The graph is not public, so nothing embeds it.{/if}
        This cannot be undone.
      </p>
    </Confirm>
  {/if}
{:else}
  <EmptyState title="Not found" href="/admin/graphs" linkText="Back to the graphs">There is no such graphs page.</EmptyState>
{/if}

<style>
  .preview {
    margin-top: var(--sp-3);
    min-height: 3rem;
  }
  .preview img {
    display: block;
    max-width: 100%;
    height: auto;
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
  }
  .preview img[hidden] {
    display: none;
  }
  .adm-btn[aria-pressed='true'] {
    border-color: var(--accent);
    color: var(--text);
    box-shadow: inset 0 -2px 0 var(--accent);
  }
</style>
