<script lang="ts">
  // Current password, new password twice. The length line is a hint only;
  // whether a password is acceptable is the server's decision, and its
  // reason is shown as it comes.
  import { tick } from 'svelte';
  import { ApiError } from './client';
  import { newPasswordProblem, passwordLengthHint } from './forms';
  import { errorText } from './session.svelte';

  let {
    username,
    idPrefix,
    submitLabel = 'Change password',
    onchange,
  }: {
    username: string;
    idPrefix: string;
    submitLabel?: string;
    onchange: (current: string, next: string) => Promise<void>;
  } = $props();

  let current = $state('');
  let next = $state('');
  let repeat = $state('');
  let busy = $state(false);
  let error = $state<string | null>(null);
  // The field an error is about, so it can be marked and focused.
  type Field = 'current' | 'new' | 'repeat';
  let errorField = $state<Field | null>(null);
  let inputs = $state<Record<Field, HTMLInputElement | null>>({ current: null, new: null, repeat: null });

  const hint = $derived(passwordLengthHint(next));
  const errorId = $derived(`${idPrefix}-error`);
  const invalid = (f: Field) => (errorField === f ? 'true' : undefined);
  const describes = (f: Field) => (errorField === f ? errorId : undefined);

  function fail(text: string, field: Field | null) {
    error = text;
    errorField = field;
    if (field) void tick().then(() => inputs[field]?.focus());
  }

  async function submit(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    const problem = newPasswordProblem(next, repeat);
    if (problem) {
      fail(problem, next === '' ? 'new' : 'repeat');
      return;
    }
    busy = true;
    error = null;
    errorField = null;
    const cur = current;
    const nw = next;
    try {
      await onchange(cur, nw);
      current = next = repeat = '';
    } catch (err) {
      const kind = err instanceof ApiError ? err.kind : null;
      fail(errorText(err), kind === 'credentials' ? 'current' : kind === 'policy' ? 'new' : null);
    } finally {
      busy = false;
    }
  }
</script>

<form class="adm-form" method="post" onsubmit={submit} data-testid="{idPrefix}-form">
  {#if error}
    <p class="adm-msg" id={errorId} data-kind="error" role="alert" data-testid="{idPrefix}-error">{error}</p>
  {/if}
  <!-- For password managers: which account the new password belongs to. -->
  <input class="adm-offscreen" type="text" name="username" autocomplete="username" value={username} readonly tabindex="-1" aria-hidden="true" />
  <div class="adm-field">
    <label for="{idPrefix}-current">Current password</label>
    <input id="{idPrefix}-current" name="current-password" type="password" autocomplete="current-password"
      aria-invalid={invalid('current')}
      aria-describedby={describes('current')}
      required
      bind:value={current}
      bind:this={inputs.current}
    />
  </div>
  <div class="adm-field">
    <label for="{idPrefix}-new">New password</label>
    <input
      id="{idPrefix}-new"
      name="new-password"
      type="password"
      autocomplete="new-password"
      aria-invalid={invalid('new')}
      aria-describedby={errorField === 'new' ? `${idPrefix}-hint ${errorId}` : `${idPrefix}-hint`}
      required
      bind:value={next}
      bind:this={inputs.new}
    />
    <p class="adm-hint" id="{idPrefix}-hint" data-ok={hint.ok} data-testid="{idPrefix}-hint">
      {hint.text} A long passphrase works well; no special characters are required.
    </p>
  </div>
  <div class="adm-field">
    <label for="{idPrefix}-repeat">New password again</label>
    <input id="{idPrefix}-repeat" name="new-password-repeat" type="password" autocomplete="new-password"
      aria-invalid={invalid('repeat')}
      aria-describedby={describes('repeat')}
      required
      bind:value={repeat}
      bind:this={inputs.repeat}
    />
  </div>
  <div class="adm-actions">
    <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Saving…' : submitLabel}</button>
  </div>
</form>
