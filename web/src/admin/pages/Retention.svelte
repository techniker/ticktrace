<script lang="ts">
  // How long each data series is kept. A change is first previewed by the
  // server ("up to N rows will be removed") and applied only after the
  // dialog is confirmed.
  import { tick } from 'svelte';
  import { ApiError } from '../client';
  import Confirm from '../Confirm.svelte';
  import Field from '../Field.svelte';
  import { fieldErrors, type RetentionResult, type RetentionSeries } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, errorWithReference, session } from '../session.svelte';
  import { retentionInput, retentionText } from '../units';

  let { rest: _rest }: PageProps = $props();

  let series = $state<RetentionSeries[] | null>(null);
  let loadError = $state<string | null>(null);
  let note = $state<string | null>(null);
  let busy = $state(false);

  let editing = $state<string | null>(null);
  let input = $state('');
  let fieldError = $state<string | null>(null);
  let error = $state<string | null>(null);

  let preview = $state<RetentionResult | null>(null);
  let pendingText = '';
  let applyError = $state<string | null>(null);

  // Time limits above what the server allows itself (internal/admin and
  // internal/store), so the page does not give up while the server is still
  // at work. Preview: the row count gets 20 s (DefaultRetentionTimeout),
  // plus 5 s for the audit entry. Apply: the count (20 s), applying the
  // policies (2 min, retentionApplyTimeout), undoing a failed apply (30 s,
  // RetentionUndoTimeout) and the audit entry (5 s): 175 s.
  const PREVIEW_LIMIT_MS = 40_000;
  const APPLY_LIMIT_MS = 200_000;

  /** A change that was sent and got no answer; said at the top, not in the dialog. */
  let unanswered = $state<string | null>(null);

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';
  const NUM = new Intl.NumberFormat('en-GB');

  async function load() {
    loadError = null;
    try {
      series = (await session.api.get<{ series: RetentionSeries[] }>('retention')).series;
    } catch (e) {
      if (!quiet(e)) loadError = errorText(e);
    }
  }
  $effect(() => void load());

  function open(s: RetentionSeries) {
    editing = s.series;
    input = retentionInput(s.effective_s);
    fieldError = error = note = unanswered = null;
  }

  /** The server's words for a failed preview or change. */
  function explain(e: unknown): { field: string | null; general: string | null } {
    const f = fieldErrors(e);
    const field = f.retention ?? f.series ?? null;
    if (field) return { field, general: null };
    if (e instanceof ApiError && e.kind === 'timeout') {
      return { field: null, general: 'Counting the rows took too long and was stopped; nothing was changed. Try again, or use the command line for very large tables.' };
    }
    // Anything else in the server's words, with its reference: a retention
    // change that is already running (409), or one that failed half-way.
    return { field: null, general: quiet(e) ? null : errorWithReference(e) };
  }

  async function askPreview(e: SubmitEvent) {
    e.preventDefault();
    if (busy || editing === null) return;
    busy = true;
    fieldError = error = unanswered = null;
    pendingText = input.trim();
    try {
      preview = await session.api.post<RetentionResult>(
        'retention',
        { series: editing, retention: pendingText, preview: true, confirm: false },
        { timeoutMs: PREVIEW_LIMIT_MS },
      );
      applyError = null;
    } catch (err) {
      ({ field: fieldError, general: error } = explain(err));
    } finally {
      busy = false;
    }
  }

  async function apply() {
    if (!preview) return;
    busy = true;
    applyError = null;
    try {
      const res = await session.api.post<RetentionResult>(
        'retention',
        { series: preview.series, retention: pendingText, preview: false, confirm: true },
        { timeoutMs: APPLY_LIMIT_MS },
      );
      note = `${res.series}: now kept ${retentionText(res.to_s)}.`;
      preview = null;
      editing = null;
      await load();
    } catch (err) {
      if (err instanceof ApiError && err.kind === 'no_answer') {
        // The server may still be applying it. No second try from an open
        // dialog: close it, say so, and show what is stored now.
        unanswered = err.message;
        preview = null;
        editing = null;
        await load();
        await tick();
      } else {
        const x = explain(err);
        applyError = x.field ?? x.general;
      }
    } finally {
      busy = false;
    }
  }
</script>

<h1>Retention</h1>
<p class="adm-muted">How long each kind of data is kept. Older data is removed in the background, in whole chunks.</p>
{#if loadError}<p class="adm-msg" data-kind="error" role="alert">{loadError}</p>{/if}
{#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="retention-note">{note}</p>{/if}
{#if unanswered}
  <div class="adm-msg" data-kind="warn" role="alert" data-testid="retention-unanswered">
    <p>{unanswered}</p>
    <div class="adm-actions">
      <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={load}>Reload</button>
    </div>
  </div>
{/if}

{#if series}
  <div class="adm-table-wrap">
    <table class="adm-table" data-stack data-testid="retention-table">
      <thead><tr><th>Series</th><th>Kept</th><th>Default</th><th>Minimum</th><th></th></tr></thead>
      <tbody>
        {#each series as s (s.series)}
          <tr data-testid="retention-row-{s.series}">
            <td data-head>{s.series}</td>
            <td data-label="Kept" data-testid="retention-kept-{s.series}">
              {retentionText(s.effective_s)}
              {#if s.custom}<span class="adm-tag">changed</span>{/if}
              {#if s.invalid}<br /><span class="adm-field-error">Stored value “{s.stored}” is not used: {s.invalid}</span>{/if}
            </td>
            <td data-label="Default">{retentionText(s.default_s)}</td>
            <td data-label="Minimum">{retentionText(s.minimum_s)}</td>
            <td><button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => open(s)} aria-label="Change {s.series}">Change</button></td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

{#if editing !== null}
  <section class="adm-panel" aria-labelledby="ret-h-edit">
    <h2 id="ret-h-edit">Change {editing}</h2>
    {#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="retention-error">{error}</p>{/if}
    <form class="adm-form" method="post" onsubmit={askPreview} data-testid="retention-form" novalidate>
      <Field id="ret-value" label="Keep for" error={fieldError} hint="Days as 30d, hours as 720h, or forever where the series allows it.">
        {#snippet children(a)}<input {...a} type="text" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={input} />{/snippet}
      </Field>
      <div class="adm-actions">
        <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Preview the change'}</button>
        <button class="adm-btn" data-kind="plain" type="button" onclick={() => (editing = null)}>Cancel</button>
      </div>
    </form>
  </section>
{/if}

<Confirm
  open={preview !== null}
  title={preview?.shortening ? 'Shorten the retention and delete data?' : 'Change the retention?'}
  confirmLabel={preview?.shortening ? 'Delete older data and apply' : 'Apply'}
  danger={preview?.shortening ?? false}
  {busy}
  error={applyError}
  onconfirm={apply}
  oncancel={() => (preview = null)}
>
  {#if preview}
    <p data-testid="retention-preview">
      <b>{preview.series}</b>: {retentionText(preview.from_s)} → {retentionText(preview.to_s)}.
    </p>
    {#if preview.shortening}
      <p data-testid="retention-rows">
        {#if preview.rows_up_to === null}
          An unknown number of rows will be removed (they could not be counted in time): everything older than
          {retentionText(preview.to_s)}.
        {:else}
          Up to {NUM.format(preview.rows_up_to)} rows will be removed: everything older than {retentionText(preview.to_s)}.
        {/if}
        This cannot be undone.
      </p>
    {:else}
      <p data-testid="retention-rows">No data is removed by this change.</p>
    {/if}
  {/if}
</Confirm>
