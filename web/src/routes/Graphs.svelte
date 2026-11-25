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

  let graphs = $state.raw<GraphDef[] | null>(null);
  let error = $state<string | null>(null);
  // null: each graph at its definition's default range.
  let range = $state<RangeKey | null>(null);
  let theme = $state<GraphTheme>('dark');
  let size = $state(0);
  const fields: Record<string, HTMLTextAreaElement | undefined> = $state({});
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

<h1>Graphs</h1>

<div class="controls" data-testid="graph-controls">
  <div class="group" role="group" aria-label="Graph time range">
    <button type="button" aria-pressed={range === null} onclick={() => (range = null)}>default</button>
    {#each RANGES as r (r)}
      <button type="button" aria-pressed={range === r} onclick={() => (range = r)}>{r}</button>
    {/each}
  </div>
  <div class="group" role="group" aria-label="Image theme">
    {#each ['dark', 'light'] as const as t (t)}
      <button type="button" aria-pressed={theme === t} onclick={() => (theme = t)}>{t}</button>
    {/each}
  </div>
  <div class="group" role="group" aria-label="Image size">
    {#each GRAPH_SIZES as s, i (i)}
      <button type="button" aria-pressed={size === i} onclick={() => (size = i)}>{s.w}×{s.h}</button>
    {/each}
  </div>
</div>

{#if error}
  <p class="warn" role="alert" data-testid="graphs-error">{error}</p>
{:else if graphs === null}
  <p class="muted">Loading…</p>
{:else if graphs.length === 0}
  <p class="muted" data-testid="graphs-empty">No public graphs are defined.</p>
{:else}
  <ul class="list">
    {#each graphs as g (g.slug)}
      {@const params = paramsFor(g)}
      {@const url = graphUrl(origin, g, params)}
      {@const src = previewSrc(url, retries[g.slug] ?? 0)}
      {@const state = previewState(src, loaded[g.slug], failed[g.slug])}
      <li class="card" data-testid="graph-{g.slug}">
        <div class="title">
          <h2>{g.title || g.slug}</h2>
          <span class="muted small">{GRAPH_TYPE_NAME[g.type] ?? g.type} · default range {g.default_range}</span>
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
            <span class="badge" data-testid="preview-loading-{g.slug}">Rendering…</span>
          {:else if state === 'error'}
            <p class="warn small preview-error" data-testid="preview-error-{g.slug}">
              The preview could not be loaded (the renderer may be busy).
              <button type="button" class="retry" onclick={() => retry(g.slug)}>Retry</button>
            </p>
          {/if}
        </div>
        <label class="small muted" for="snippet-{g.slug}">HTML snippet</label>
        <div class="snippet">
          <textarea
            id="snippet-{g.slug}"
            readonly
            rows="2"
            spellcheck="false"
            data-testid="snippet-{g.slug}"
            bind:this={fields[g.slug]}
            value={imgSnippet(origin, g, params)}
          ></textarea>
          <button type="button" class="copy" onclick={() => copy(g)}>Copy</button>
        </div>
        <p class="small muted copy-status" aria-live="polite" data-testid="copy-status-{g.slug}">
          {copyResult[g.slug] ? COPY_MESSAGE[copyResult[g.slug]!] : ''}
        </p>
      </li>
    {/each}
  </ul>
  <p class="muted small">
    Parameters: range (1h, 24h, 7d, 30d, 1y), w (320–2000 px), h (200–1200 px), theme (dark, light), bands (1: ± u or min–max bands in offset and comparison graphs of several servers; off by default). A size outside these
    bounds is refused with an error, never resized silently.
  </p>
{/if}

<style>
  h1 {
    font-size: 1.2rem;
    margin: 0 0 0.5rem;
  }
  h2 {
    font-size: 1rem;
    margin: 0;
  }
  .controls {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem 1rem;
    margin-bottom: 1rem;
  }
  .group {
    display: inline-flex;
    border: 1px solid var(--rule);
  }
  .group button {
    font: inherit;
    font-size: 0.85rem;
    background: var(--surface);
    color: var(--text-muted);
    border: 0;
    border-right: 1px solid var(--rule);
    padding: 0.25rem 0.7rem;
    cursor: pointer;
  }
  .group button:last-child {
    border-right: 0;
  }
  .group button[aria-pressed='true'] {
    background: var(--surface-2);
    color: var(--text);
    box-shadow: inset 0 -2px 0 var(--accent);
  }
  .list {
    list-style: none;
    margin: 0;
    padding: 0;
    display: grid;
    gap: 1rem;
  }
  .card {
    border: 1px solid var(--rule);
    background: var(--surface);
    padding: 0.75rem;
    display: grid;
    gap: 0.5rem;
    min-width: 0;
  }
  .title {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0.25rem 1rem;
  }
  .preview {
    position: relative;
    max-width: 40rem;
  }
  .preview a {
    display: block;
  }
  .preview[data-state='loading'] img {
    opacity: 0.5;
  }
  .badge {
    position: absolute;
    top: 0.5rem;
    right: 0.5rem;
    font-size: 0.75rem;
    background: var(--surface-2);
    color: var(--text-muted);
    border: 1px solid var(--rule);
    padding: 0.1rem 0.4rem;
  }
  .preview-error {
    margin: 0;
    padding: 0.75rem;
    border: 1px solid var(--rule);
  }
  .retry {
    font: inherit;
    background: var(--surface-2);
    color: var(--text);
    border: 1px solid var(--rule);
    padding: 0.1rem 0.6rem;
    margin-left: 0.5rem;
    cursor: pointer;
  }
  .copy-status {
    margin: 0;
    min-height: 1.2em;
  }
  .preview img {
    display: block;
    width: 100%;
    height: auto;
    border: 1px solid var(--rule);
  }
  .snippet {
    display: flex;
    gap: 0.5rem;
    align-items: stretch;
  }
  textarea {
    flex: 1;
    min-width: 0;
    font-family: var(--font-mono);
    font-size: 0.8rem;
    background: var(--surface-2);
    color: var(--text);
    border: 1px solid var(--rule);
    padding: 0.4rem 0.5rem;
    resize: vertical;
  }
  .copy {
    font: inherit;
    font-size: 0.85rem;
    background: var(--surface-2);
    color: var(--text);
    border: 1px solid var(--rule);
    padding: 0 0.9rem;
    cursor: pointer;
  }
  .muted {
    color: var(--text-muted);
  }
  .warn {
    color: var(--warn);
  }
  .small {
    font-size: 0.8rem;
  }
</style>
