<script lang="ts">
  // The audit log, newest first, with filters and "load more". It can be
  // read here and nothing else. A diff lists the fields that changed;
  // secrets appear in it only as the marker "<changed>", exactly as the
  // server stores it.
  import { ApiError } from '../client';
  import Field from '../Field.svelte';
  import { AUDIT_ACTIONS, auditQueryString, diffRows, fieldErrors, localToRfc3339, pairAudit, showTime, type AuditEntry, type AuditFilters } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, session } from '../session.svelte';

  let { rest: _rest }: PageProps = $props();

  const PAGE = 50;

  let entries = $state<AuditEntry[] | null>(null);
  let next = $state('');
  let error = $state<string | null>(null);
  let errors = $state<Record<string, string>>({});
  let busy = $state(false);
  let open = $state<Record<number, boolean>>({});

  // The filter fields, and the filters of the list on screen.
  let form = $state({ actor: '', action: '', result: '', from: '', to: '' });
  let applied: AuditFilters = { actor: '', action: '', result: '', from: '', to: '' };

  // A change is logged as "requested" and then with its outcome; the two
  // are one row here (pairAudit).
  const rows = $derived(pairAudit(entries ?? []));
  const KIND: Record<string, string> = { success: 'ok', failure: 'bad', requested: 'warn' };

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';

  async function fetchPage(cursor: string | null) {
    busy = true;
    error = null;
    try {
      const page = await session.api.get<{ entries: AuditEntry[] | null; next_cursor: string }>(
        `audit?${auditQueryString(applied, cursor, PAGE)}`,
      );
      const got = page.entries ?? [];
      entries = cursor && entries ? [...entries, ...got] : got;
      next = page.next_cursor ?? '';
    } catch (e) {
      errors = fieldErrors(e);
      if (!(e instanceof ApiError && e.kind === 'validation' && Object.keys(errors).length > 0) && !quiet(e)) error = errorText(e);
    } finally {
      busy = false;
    }
  }
  $effect(() => void fetchPage(null));

  function search(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    errors = {};
    const from = localToRfc3339(form.from);
    const to = localToRfc3339(form.to);
    if (from === null) errors = { ...errors, from: 'Enter a date and time.' };
    if (to === null) errors = { ...errors, to: 'Enter a date and time.' };
    if (from === null || to === null) return;
    applied = { actor: form.actor, action: form.action, result: form.result, from, to };
    open = {};
    void fetchPage(null);
  }

  function reset() {
    form = { actor: '', action: '', result: '', from: '', to: '' };
    applied = { actor: '', action: '', result: '', from: '', to: '' };
    errors = {};
    open = {};
    void fetchPage(null);
  }
</script>

<h1>Audit log</h1>
<p class="adm-muted">
  Every sign-in event and every change made here or on the command line. A change is logged when it is requested and
  again with its outcome; the two are shown as one row. Times are in your timezone.
</p>

<form class="adm-form adm-panel" data-wide="full" method="get" onsubmit={search} data-testid="audit-filters" novalidate>
  <div class="adm-cols aud-filters" data-min="wide">
    <Field id="aud-actor" label="Actor" error={errors.actor} hint="A username, exactly.">
      {#snippet children(a)}<input {...a} type="text" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={form.actor} />{/snippet}
    </Field>
    <Field id="aud-action" label="Action" error={errors.action} hint="Exact, or a beginning with *, e.g. server.*">
      {#snippet children(a)}<input {...a} type="text" autocomplete="off" autocapitalize="none" spellcheck="false" list="aud-actions" bind:value={form.action} />{/snippet}
    </Field>
    <Field id="aud-result" label="Result" error={errors.result}>
      {#snippet children(a)}
        <select {...a} bind:value={form.result}>
          <option value="">any</option>
          <option value="success">success</option>
          <option value="failure">failure</option>
          <option value="requested">requested (the entry written before a change is tried)</option>
        </select>
      {/snippet}
    </Field>
    <Field id="aud-from" label="From" error={errors.from}>
      {#snippet children(a)}<input {...a} type="datetime-local" bind:value={form.from} />{/snippet}
    </Field>
    <Field id="aud-to" label="Before" error={errors.to}>
      {#snippet children(a)}<input {...a} type="datetime-local" bind:value={form.to} />{/snippet}
    </Field>
  </div>
  <datalist id="aud-actions">
    {#each AUDIT_ACTIONS as a (a)}<option value={a}></option>{/each}
  </datalist>
  <div class="adm-actions">
    <button class="adm-btn" type="submit" disabled={busy}>Show</button>
    <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={reset}>Clear filters</button>
  </div>
</form>

{#if error}<p class="adm-msg top" data-kind="error" role="alert" data-testid="audit-error">{error}</p>{/if}

{#if entries}
  {#if entries.length === 0}
    <p class="adm-muted top" data-testid="audit-empty">No entry matches.</p>
  {:else}
    <div class="adm-table-wrap top">
      <table class="adm-table" data-stack data-testid="audit-table">
        <thead><tr><th>Time</th><th>Actor</th><th>Action</th><th>Object</th><th>Result</th><th>Reason</th><th></th></tr></thead>
        <tbody>
          {#each rows as row (row.entry.id + row.entry.time)}
            {@const en = row.entry}
            {@const changes = diffRows(en.diff)}
            <tr data-testid="audit-row" data-action={en.action}>
              <td data-label="Time">{showTime(en.time)}</td>
              <td data-label="Actor">{en.actor_name || '–'}</td>
              <td data-label="Action">{en.action}</td>
              <td data-label="Object">{en.object || '–'}</td>
              <td data-label="Result"><span class="adm-tag" data-kind={KIND[en.result]} data-testid="audit-result">{en.result}</span></td>
              <td class="wrap" data-label="Reason">{en.reason || '–'}</td>
              <td data-label="Details">
                <button class="adm-btn" data-kind="plain" data-size="small" type="button" aria-expanded={open[en.id] ? 'true' : 'false'} onclick={() => (open[en.id] = !open[en.id])}>
                  {open[en.id] ? 'Less' : changes.length > 0 ? 'Changes' : 'More'}
                </button>
              </td>
            </tr>
            {#if open[en.id]}
              <tr data-testid="audit-detail">
                <td colspan="7">
                  <div class="adm-table-detail">
                  <dl class="adm-facts">
                    <dt>Time (UTC)</dt>
                    <dd>{en.time}</dd>
                    <dt>Client address</dt>
                    <dd>{en.ip || '–'}</dd>
                    <dt>Browser</dt>
                    <dd>{en.ua || '–'}</dd>
                    {#if en.request_id}
                      <dt>Request id</dt>
                      <dd data-testid="audit-request-id">{en.request_id}</dd>
                    {/if}
                    {#if row.requested}
                      <dt>Requested at</dt>
                      <dd data-testid="audit-requested-at">{row.requested.time}</dd>
                    {:else if en.result === 'requested'}
                      <dt>Outcome</dt>
                      <dd>Not among the entries loaded. If none follows, the change was started and its result was not recorded.</dd>
                    {/if}
                  </dl>
                  {#if changes.length > 0}
                    <div class="adm-table-wrap diff-wrap">
                    <table class="adm-table diff" data-testid="audit-diff">
                      <thead><tr><th>Field</th><th>Before</th><th>After</th></tr></thead>
                      <tbody>
                        {#each changes as r (r.key)}
                          <tr>
                            <td>{r.key}</td>
                            <td class="wrap">{r.before === '' ? '–' : r.before}</td>
                            <td class="wrap">{r.after === '' ? '–' : r.after}</td>
                          </tr>
                        {/each}
                      </tbody>
                    </table>
                    </div>
                  {:else}
                    <p class="adm-muted">No field changes recorded for this entry.</p>
                  {/if}
                  </div>
                </td>
              </tr>
            {/if}
          {/each}
        </tbody>
      </table>
    </div>
    <div class="adm-actions">
      {#if next}
        <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={() => fetchPage(next)} data-testid="audit-more">
          {busy ? 'Loading…' : 'Load older entries'}
        </button>
      {:else}
        <span class="adm-hint" data-testid="audit-end">End of the log for these filters.</span>
      {/if}
      <span class="adm-hint" data-testid="audit-count">{entries.length} entries loaded, {rows.length} rows.</span>
    </div>
  {/if}
{:else if !error}
  <p class="adm-muted top" role="status">Loading…</p>
{/if}

<style>
  .top {
    margin-top: var(--sp-4);
  }
  @media (min-width: 1100px) {
    .aud-filters {
      grid-template-columns: 1fr 1fr 1fr 1.3fr 1.3fr;
    }
  }
  .diff-wrap {
    width: fit-content;
    max-width: 100%;
    margin-bottom: 0;
  }
  .diff {
    width: auto;
    min-width: min(100%, 30rem);
  }
</style>
