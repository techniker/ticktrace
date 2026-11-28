<script lang="ts">
  // Gallery of the public graph definitions: a preview of each PNG and the
  // copy-paste <img> snippet that hot-links it. The preview loads the exact
  // URL of the snippet (shown scaled down), so what is seen here is what an
  // embedding page gets.
  import { onMount } from 'svelte';
  import {
    COPY_MESSAGE,
    GRAPH_SIZES,
    GRAPH_TYPE_NAME,
    copyText,
    fetchGraphs,
    graphRange,
    graphUrl,
    imgSnippet,
    previewSrc,
    previewState,
    type CopyResult,
    type GraphDef,
    type GraphTheme,
  } from '../lib/gallery';
  import { RANGES, type RangeKey } from '../lib/charts/ranges';
  import EmptyState from '../lib/ui/EmptyState.svelte';
  import Segmented from '../lib/ui/Segmented.svelte';

  const RANGE_OPTIONS = [{ value: 'default', label: 'default' }, ...RANGES.map((r) => ({ value: r, label: r }))];
  const THEME_OPTIONS = [
    { value: 'dark', label: 'dark' },
    { value: 'light', label: 'light' },
  ] as const;
  const SIZE_OPTIONS = GRAPH_SIZES.map((s, i) => ({ value: String(i), label: `${s.w}×${s.h}` }));

  let graphs = $state.raw<GraphDef[] | null>(null);
  let error = $state<string | null>(null);
  // null: each graph at its definition's default range.
  let range = $state<RangeKey | null>(null);
  let theme = $state<GraphTheme>('dark');
  let size = $state(0);
  const fields: Record<string, HTMLInputElement | undefined> = $state({});
  // Per definition: the outcome of the last copy, the last preview src that
  // loaded and that failed, and the retry counter of the preview.
  const copyResult: Record<string, CopyResult | undefined> = $state({});
  const loaded: Record<string, string | undefined> = $state({});
  const failed: Record<string, string | undefined> = $state({});
  const retries: Record<string, number> = $state({});

  const origin = location.origin;
  const paramsFor = (def: GraphDef) => ({
    range: graphRange(def, range),
    w: GRAPH_SIZES[size].w,
    h: GRAPH_SIZES[size].h,
    theme,
  });

  onMount(() => {
    fetchGraphs().then(
      (g) => (graphs = g),
      (err) => {
        console.error('graphs: list unavailable', err);
        error = 'The graph list could not be loaded.';
      },
    );
  });

  async function copy(def: GraphDef) {
    const r = await copyText(imgSnippet(origin, def, paramsFor(def)), navigator.clipboard);
    if (r === 'selected') {
      // No clipboard access (plain http, denied): select the text so it
      // can be copied by hand.
      fields[def.slug]?.focus();
      fields[def.slug]?.select();
    }
    // Clear first so the same message is announced again on a second copy.
    copyResult[def.slug] = undefined;
    setTimeout(() => (copyResult[def.slug] = r), 50);
  }

  function retry(slug: string) {
    retries[slug] = (retries[slug] ?? 0) + 1;
  }
</script>

<header class="page-head">
  <div>
    <h1>Graphs</h1>
    <p class="meta">PNG graphs to embed in other pages: pick the range, theme and size, then copy the snippet.</p>
  </div>
</header>

<div class="panel toolbar" data-testid="graph-controls">
  <div class="tool">
    <span class="tool-label">Range</span>
    <Segmented
      options={RANGE_OPTIONS}
      value={range ?? 'default'}
      label="Graph time range"
      onchange={(v) => (range = v === 'default' ? null : (v as RangeKey))}
    />
  </div>
  <div class="tool">
    <span class="tool-label">Theme</span>
    <Segmented options={THEME_OPTIONS} value={theme} label="Image theme" onchange={(v) => (theme = v)} />
  </div>
  <div class="tool">
    <span class="tool-label">Size</span>
    <Segmented options={SIZE_OPTIONS} value={String(size)} label="Image size" onchange={(v) => (size = Number(v))} />
  </div>
</div>

{#if error}
  <p class="note" data-kind="error" role="alert" data-testid="graphs-error">{error}</p>
{:else if graphs === null}
  <div class="list" aria-busy="true">
    {#each [0, 1] as i (i)}<div class="panel"><span class="skeleton w-40"></span><span class="skeleton tall"></span></div>{/each}
    <span class="sr-only" role="status">Loading…</span>
  </div>
{:else if graphs.length === 0}
  <EmptyState title="No public graphs" level={2}><span data-testid="graphs-empty">No public graphs are defined.</span></EmptyState>
{:else}
  <ul class="list">
    {#each graphs as g (g.slug)}
      {@const params = paramsFor(g)}
      {@const url = graphUrl(origin, g, params)}
      {@const src = previewSrc(url, retries[g.slug] ?? 0)}
      {@const state = previewState(src, loaded[g.slug], failed[g.slug])}
      <li class="panel card" data-testid="graph-{g.slug}">
        <div class="panel-head">
          <div class="title">
            <h2>{g.title || g.slug}</h2>
            <span class="meta">{GRAPH_TYPE_NAME[g.type] ?? g.type} · default range {g.default_range}</span>
          </div>
        </div>
        <div class="preview" aria-busy={state === 'loading'} data-state={state} data-testid="preview-box-{g.slug}">
          <a href={url} target="_blank" rel="noopener" hidden={state === 'error'}>
            <img
              {src}
              width={params.w}
              height={params.h}
              alt={g.title || g.slug}
              data-testid="preview-{g.slug}"
              onload={() => (loaded[g.slug] = src)}
              onerror={() => (failed[g.slug] = src)}
            />
          </a>
          {#if state === 'loading'}
            <span class="chip badge" data-testid="preview-loading-{g.slug}">Rendering…</span>
          {:else if state === 'error'}
            <p class="note preview-error" data-kind="warn" data-testid="preview-error-{g.slug}">
              The preview could not be loaded (the renderer may be busy).
              <button type="button" class="btn" data-kind="plain" onclick={() => retry(g.slug)}>Retry</button>
            </p>
          {/if}
        </div>
        <label class="snippet-label" for="snippet-{g.slug}">HTML snippet</label>
        <div class="snippet">
          <input
            id="snippet-{g.slug}"
            class="ctl"
            type="text"
            readonly
            spellcheck="false"
            data-testid="snippet-{g.slug}"
            bind:this={fields[g.slug]}
            value={imgSnippet(origin, g, params)}
          />
          <button type="button" class="btn" data-kind="plain" onclick={() => copy(g)}>Copy</button>
          <span class="copy-status" aria-live="polite" data-testid="copy-status-{g.slug}"
            >{copyResult[g.slug] ? COPY_MESSAGE[copyResult[g.slug]!] : ''}</span
          >
        </div>
      </li>
    {/each}
  </ul>
  <details class="disclose params">
    <summary>Embedding parameters</summary>
    <p>
      Parameters: range (1h, 24h, 7d, 30d, 1y), w (320–2000 px), h (200–1200 px), theme (dark, light), bands (1: ± u or
      min–max bands in offset and comparison graphs of several servers; off by default). A size outside these bounds is
      refused with an error, never resized silently.
    </p>
  </details>
{/if}

<style>
  .toolbar {
    flex-direction: row;
    flex-wrap: wrap;
    gap: var(--sp-3) var(--sp-6);
    margin-bottom: var(--sp-4);
  }
  .tool {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    min-width: 0;
  }
  .tool-label {
    color: var(--text-muted);
    font-size: var(--fs-xs);
    letter-spacing: 0.04em;
    text-transform: uppercase;
  }
  .list {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 34rem), 1fr));
    gap: var(--sp-4);
    margin: 0;
    padding: 0;
    list-style: none;
  }
  .card {
    gap: var(--sp-2);
  }
  .card .panel-head {
    margin-bottom: var(--sp-1);
  }
  .card h2 {
    font-size: var(--fs-md);
  }
  .preview {
    position: relative;
  }
  .preview a {
    display: block;
  }
  .preview a[hidden] {
    display: none;
  }
  .preview[data-state='loading'] img {
    opacity: 0.5;
  }
  .preview img {
    display: block;
    width: 100%;
    height: auto;
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
  }
  .badge {
    position: absolute;
    top: var(--sp-2);
    right: var(--sp-2);
  }
  .preview-error {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2);
    margin: 0;
  }
  .snippet-label {
    margin-top: var(--sp-2);
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .snippet {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2);
  }
  .snippet input {
    flex: 1 1 12rem;
    min-width: 0;
    min-height: var(--tap);
    font-size: var(--fs-xs);
    text-overflow: ellipsis;
  }
  .snippet .btn {
    min-height: var(--tap);
  }
  .copy-status {
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .params {
    margin-top: var(--sp-4);
  }
  .params p {
    margin: var(--sp-1) 0 0;
    max-width: 75ch;
  }
</style>
