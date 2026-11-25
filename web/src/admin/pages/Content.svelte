<script lang="ts">
  // The links and text blocks of the public dashboard: add, edit, delete,
  // reorder. A text's preview is rendered by the server (the same renderer
  // as the public page); only that HTML is put into the page.
  import { ApiError } from '../client';
  import Confirm from '../Confirm.svelte';
  import Field from '../Field.svelte';
  import { fieldErrors, moved, unplaced, type Link, type TextBlock } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, session } from '../session.svelte';

  let { rest: _rest }: PageProps = $props();

  let links = $state<Link[] | null>(null);
  let texts = $state<TextBlock[] | null>(null);
  let loadError = $state<string | null>(null);
  let busy = $state(false);

  // Links
  let linkNote = $state<string | null>(null);
  let linkError = $state<string | null>(null);
  let linkErrors = $state<Record<string, string>>({});
  /** 0 = the "add" form, otherwise the id being edited, null = none open. */
  let linkEdit = $state<number | null>(null);
  let linkForm = $state({ title: '', url: '' });

  // Texts
  let textNote = $state<string | null>(null);
  let textError = $state<string | null>(null);
  let textErrors = $state<Record<string, string>>({});
  let textEdit = $state<number | null>(null);
  let textForm = $state({ markdown: '' });
  let preview = $state<string | null>(null);
  let previewError = $state<string | null>(null);

  let removing = $state<{ kind: 'link' | 'text'; id: number; what: string } | null>(null);
  let removeError = $state<string | null>(null);

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';
  // What is not shown at a field: other errors, and messages about fields the form does not have.
  const general = (e: unknown, fields: Record<string, string>) =>
    e instanceof ApiError && e.kind === 'validation' && Object.keys(fields).length > 0
      ? unplaced(fields, ['title', 'url', 'markdown'])
      : quiet(e)
        ? null
        : errorText(e);

  async function load() {
    loadError = null;
    try {
      const [l, t] = await Promise.all([
        session.api.get<{ links: Link[] }>('links'),
        session.api.get<{ texts: TextBlock[] }>('texts'),
      ]);
      links = l.links;
      texts = t.texts;
    } catch (e) {
      if (!quiet(e)) loadError = errorText(e);
    }
  }
  $effect(() => void load());

  function openLink(l: Link | null) {
    linkEdit = l ? l.id : 0;
    linkForm = { title: l?.title ?? '', url: l?.url ?? '' };
    linkErrors = {};
    linkError = linkNote = null;
  }

  async function saveLink(e: SubmitEvent) {
    e.preventDefault();
    if (busy || linkEdit === null) return;
    busy = true;
    linkErrors = {};
    linkError = null;
    try {
      const body = { title: linkForm.title, url: linkForm.url.trim() };
      if (linkEdit === 0) await session.api.post('links', body);
      else await session.api.request('PUT', `links/${linkEdit}`, body);
      linkNote = linkEdit === 0 ? 'Link added.' : 'Link saved.';
      linkEdit = null;
      await load();
    } catch (err) {
      linkErrors = fieldErrors(err);
      linkError = general(err, linkErrors);
    } finally {
      busy = false;
    }
  }

  async function reorder(kind: 'links' | 'texts', index: number, delta: -1 | 1) {
    const list = kind === 'links' ? links : texts;
    const ids = list ? moved(list.map((x) => x.id), index, delta) : null;
    if (busy || !ids) return;
    busy = true;
    if (kind === 'links') linkError = linkNote = null;
    else textError = textNote = null;
    try {
      const res = await session.api.post<{ links?: Link[]; texts?: TextBlock[] }>(`${kind}/order`, { ids });
      if (kind === 'links' && res.links) links = res.links;
      if (kind === 'texts' && res.texts) texts = res.texts;
    } catch (err) {
      if (!quiet(err)) {
        if (kind === 'links') linkError = errorText(err);
        else textError = errorText(err);
      }
      // Someone else may have changed the list: show what is stored.
      await load();
    } finally {
      busy = false;
    }
  }

  function openText(t: TextBlock | null) {
    textEdit = t ? t.id : 0;
    textForm = { markdown: t?.markdown ?? '' };
    textErrors = {};
    textError = textNote = null;
    preview = previewError = null;
  }

  async function showPreview() {
    if (busy) return;
    busy = true;
    previewError = null;
    textErrors = {};
    try {
      preview = (await session.api.post<{ html: string }>('texts/preview', { markdown: textForm.markdown })).html;
    } catch (err) {
      preview = null;
      textErrors = fieldErrors(err);
      previewError = general(err, textErrors);
    } finally {
      busy = false;
    }
  }

  async function saveText(e: SubmitEvent) {
    e.preventDefault();
    if (busy || textEdit === null) return;
    busy = true;
    textErrors = {};
    textError = null;
    try {
      const body = { markdown: textForm.markdown };
      if (textEdit === 0) await session.api.post('texts', body);
      else await session.api.request('PUT', `texts/${textEdit}`, body);
      textNote = textEdit === 0 ? 'Text added.' : 'Text saved.';
      textEdit = null;
      preview = null;
      await load();
    } catch (err) {
      textErrors = fieldErrors(err);
      textError = general(err, textErrors);
    } finally {
      busy = false;
    }
  }

  async function remove() {
    if (!removing) return;
    busy = true;
    removeError = null;
    try {
      await session.api.request('DELETE', `${removing.kind}s/${removing.id}`);
      if (removing.kind === 'link') linkNote = 'Link deleted.';
      else textNote = 'Text deleted.';
      removing = null;
      await load();
    } catch (err) {
      removeError = errorText(err);
    } finally {
      busy = false;
    }
  }

  /**
   * Links inside the preview open in a new tab without handing this page to
   * the target: a click in a preview must not leave the admin area or carry
   * its address along.
   */
  function outward(node: HTMLElement, _html: string) {
    const mark = () => {
      for (const a of node.querySelectorAll('a[href]')) {
        a.setAttribute('target', '_blank');
        a.setAttribute('rel', 'noopener noreferrer');
      }
    };
    mark();
    return { update: () => mark() };
  }

  const firstLine = (md: string) => {
    const l = md.split('\n').find((x) => x.trim() !== '') ?? '';
    return l.length > 80 ? `${l.slice(0, 80)}…` : l;
  };
</script>

<h1>Links and text</h1>
<p class="adm-muted">Shown on the public dashboard below the servers, in this order.</p>
{#if loadError}<p class="adm-msg" data-kind="error" role="alert">{loadError}</p>{/if}

{#snippet linkFields()}
  <form class="adm-form" data-wide method="post" onsubmit={saveLink} data-testid="link-form" novalidate>
    {#if linkError}<p class="adm-msg" data-kind="error" role="alert">{linkError}</p>{/if}
    <Field id="link-title" label="Title" error={linkErrors.title}>
      {#snippet children(a)}<input {...a} type="text" autocomplete="off" bind:value={linkForm.title} />{/snippet}
    </Field>
    <Field id="link-url" label="Address" error={linkErrors.url} hint="An absolute http or https address.">
      {#snippet children(a)}<input {...a} type="url" autocomplete="off" inputmode="url" bind:value={linkForm.url} />{/snippet}
    </Field>
    <div class="adm-actions">
      <button class="adm-btn" type="submit" disabled={busy}>{linkEdit === 0 ? 'Add link' : 'Save link'}</button>
      <button class="adm-btn" data-kind="plain" type="button" onclick={() => (linkEdit = null)}>Cancel</button>
    </div>
  </form>
{/snippet}

{#snippet textFields()}
  <form class="adm-form" data-wide method="post" onsubmit={saveText} data-testid="text-form" novalidate>
    {#if textError}<p class="adm-msg" data-kind="error" role="alert">{textError}</p>{/if}
    <Field id="text-markdown" label="Text (Markdown)" error={textErrors.markdown} hint="Headings, emphasis, lists and links. Raw HTML, images and scripts are dropped.">
      {#snippet children(a)}
        <!-- A preview shows the text it was made from: it goes when the text changes. -->
        <textarea {...a} rows="8" bind:value={textForm.markdown} oninput={() => ((preview = null), (previewError = null))}></textarea>
      {/snippet}
    </Field>
    <div class="adm-actions">
      <button class="adm-btn" type="submit" disabled={busy}>{textEdit === 0 ? 'Add text' : 'Save text'}</button>
      <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={showPreview} data-testid="text-preview-button">Preview</button>
      <button class="adm-btn" data-kind="plain" type="button" onclick={() => ((textEdit = null), (preview = null))}>Cancel</button>
    </div>
    {#if previewError}<p class="adm-msg" data-kind="error" role="alert">{previewError}</p>{/if}
    {#if preview !== null}
      <div>
        <p class="adm-hint">As the public page will show it:</p>
        <!-- HTML from the server's Markdown renderer, the one the public page uses; nothing else is inserted as HTML. -->
        <div class="adm-preview" data-testid="text-preview" use:outward={preview}>{@html preview}</div>
      </div>
    {/if}
  </form>
{/snippet}

{#if links}
  <section class="adm-panel" aria-labelledby="con-h-links" data-testid="links-panel">
    <h2 id="con-h-links">Links</h2>
    {#if linkNote}<p class="adm-msg" data-kind="ok" role="status" data-testid="links-note">{linkNote}</p>{/if}
    {#if linkError && linkEdit === null}<p class="adm-msg" data-kind="error" role="alert">{linkError}</p>{/if}
    {#if links.length === 0}
      <p class="adm-muted">No link yet.</p>
    {:else}
      <ol class="adm-list" data-testid="links-list">
        {#each links as l, i (l.id)}
          <li>
            {#if linkEdit === l.id}
              {@render linkFields()}
            {:else}
              <div class="adm-item-head">
                <span><b>{l.title}</b><br /><span class="adm-muted">{l.url}</span></span>
                <span class="adm-row-actions">
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy || i === 0} onclick={() => reorder('links', i, -1)} aria-label="Move {l.title} up">Up</button>
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy || i === links.length - 1} onclick={() => reorder('links', i, 1)} aria-label="Move {l.title} down">Down</button>
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => openLink(l)} aria-label="Edit {l.title}">Edit</button>
                  <button class="adm-btn" data-kind="danger" data-size="small" type="button" disabled={busy} onclick={() => ((removing = { kind: 'link', id: l.id, what: l.title }), (removeError = null))} aria-label="Delete {l.title}">Delete</button>
                </span>
              </div>
            {/if}
          </li>
        {/each}
      </ol>
    {/if}
    {#if linkEdit === 0}
      {@render linkFields()}
    {:else if linkEdit === null}
      <div class="adm-actions"><button class="adm-btn" type="button" onclick={() => openLink(null)} data-testid="link-add">Add a link</button></div>
    {/if}
  </section>
{/if}

{#if texts}
  <section class="adm-panel" aria-labelledby="con-h-texts" data-testid="texts-panel">
    <h2 id="con-h-texts">Text</h2>
    {#if textNote}<p class="adm-msg" data-kind="ok" role="status" data-testid="texts-note">{textNote}</p>{/if}
    {#if textError && textEdit === null}<p class="adm-msg" data-kind="error" role="alert">{textError}</p>{/if}
    {#if texts.length === 0}
      <p class="adm-muted">No text yet.</p>
    {:else}
      <ol class="adm-list" data-testid="texts-list">
        {#each texts as t, i (t.id)}
          <li>
            {#if textEdit === t.id}
              {@render textFields()}
            {:else}
              <div class="adm-item-head">
                <span>{firstLine(t.markdown)}</span>
                <span class="adm-row-actions">
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy || i === 0} onclick={() => reorder('texts', i, -1)} aria-label="Move text {i + 1} up">Up</button>
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy || i === texts.length - 1} onclick={() => reorder('texts', i, 1)} aria-label="Move text {i + 1} down">Down</button>
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => openText(t)} aria-label="Edit text {i + 1}">Edit</button>
                  <button class="adm-btn" data-kind="danger" data-size="small" type="button" disabled={busy} onclick={() => ((removing = { kind: 'text', id: t.id, what: firstLine(t.markdown) }), (removeError = null))} aria-label="Delete text {i + 1}">Delete</button>
                </span>
              </div>
            {/if}
          </li>
        {/each}
      </ol>
    {/if}
    {#if textEdit === 0}
      {@render textFields()}
    {:else if textEdit === null}
      <div class="adm-actions"><button class="adm-btn" type="button" onclick={() => openText(null)} data-testid="text-add">Add a text</button></div>
    {/if}
  </section>
{/if}

<Confirm
  open={removing !== null}
  title={removing?.kind === 'link' ? 'Delete this link?' : 'Delete this text?'}
  confirmLabel="Delete"
  danger
  {busy}
  error={removeError}
  onconfirm={remove}
  oncancel={() => (removing = null)}
>
  <p>{removing?.what}</p>
</Confirm>
