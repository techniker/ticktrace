<script lang="ts">
  // Admin accounts: list, create, disable and enable, unlock, set a
  // password, delete. The server protects the last usable admin and the
  // signed-in user's own account; its refusal is shown as it comes.
  //
  // Creating an account and setting a password ask for the acting admin's
  // own password (and authenticator code, with two-factor on). A wrong one
  // is answered 401 "invalid credentials": that is shown at the prompt and
  // is not a lost session. Everything typed here is sent and dropped; a new
  // or reset account must change its password at the next sign-in.
  import { ApiError } from '../client';
  import Confirm from '../Confirm.svelte';
  import Field from '../Field.svelte';
  import { cleanTotpCode, newPasswordProblem, passwordLengthHint } from '../forms';
  import { fieldErrors, showTime, unplaced, type User } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, session } from '../session.svelte';

  let { rest: _rest }: PageProps = $props();

  let users = $state<User[] | null>(null);
  let loadError = $state<string | null>(null);
  let note = $state<string | null>(null);
  let error = $state<string | null>(null);
  let busy = $state(false);

  let creating = $state(false);
  let username = $state('');
  let password = $state('');
  let repeat = $state('');
  // The acting admin's own credentials, for the server's re-authentication.
  let ownPassword = $state('');
  let ownCode = $state('');
  let errors = $state<Record<string, string>>({});
  let formError = $state<string | null>(null);

  /** The account whose password is being set. */
  let resetting = $state<User | null>(null);
  let removing = $state<User | null>(null);
  let removeError = $state<string | null>(null);
  let unlocking = $state<User | null>(null);
  let unlockError = $state<string | null>(null);
  /** What an action left to do, in the server's words (enabled, but still locked). */
  let notice = $state<string | null>(null);

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';
  const me = $derived(session.me?.username ?? '');
  const hint = $derived(passwordLengthHint(password));
  const withCode = $derived(session.me?.totp_enabled === true);

  async function load() {
    loadError = null;
    try {
      users = (await session.api.get<{ users: User[] }>('users')).users;
    } catch (e) {
      if (!quiet(e)) loadError = errorText(e);
    }
  }
  $effect(() => void load());

  function clearForm() {
    username = password = repeat = ownPassword = ownCode = '';
    errors = {};
    formError = null;
  }

  /**
   * Takes everything secret out of the component and returns it for the
   * request: the new password and the acting admin's own credentials. null
   * when something that only the page can check is missing.
   */
  function takeSecrets(): { password: string; current_password: string; code?: string } | null {
    const problems: Record<string, string> = {};
    const problem = newPasswordProblem(password, repeat);
    if (problem) problems[password === '' ? 'password' : 'repeat'] = problem;
    if (ownPassword === '') problems.own = 'Enter your own password to confirm.';
    if (withCode && cleanTotpCode(ownCode) === '') problems.own_code = 'Enter a current code from your authenticator app.';
    if (Object.keys(problems).length > 0) {
      errors = problems;
      return null;
    }
    const out = { password, current_password: ownPassword, ...(withCode ? { code: cleanTotpCode(ownCode) } : {}) };
    password = repeat = ownPassword = ownCode = '';
    return out;
  }

  function failed(err: unknown) {
    errors = fieldErrors(err);
    if (err instanceof ApiError && err.kind === 'credentials') {
      // The acting admin's own password or code: still signed in, try again.
      errors = { own: withCode ? 'Your own password or code was not accepted.' : 'Your own password was not accepted.' };
      formError = null;
    } else if (err instanceof ApiError && err.kind === 'validation' && Object.keys(errors).length > 0) {
      formError = unplaced(errors, ['username', 'password']);
    } else {
      formError = quiet(err) ? null : errorText(err);
    }
  }

  async function create(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    errors = {};
    formError = note = error = notice = null;
    const secrets = takeSecrets();
    if (secrets === null) return;
    busy = true;
    try {
      const u = await session.api.post<User>('users', { username: username.trim(), ...secrets });
      note = `Account ${u.username} created. It must choose a new password at its first sign-in.`;
      creating = false;
      clearForm();
      await load();
    } catch (err) {
      failed(err);
    } finally {
      busy = false;
    }
  }

  async function setPassword(e: SubmitEvent) {
    e.preventDefault();
    if (busy || !resetting) return;
    errors = {};
    formError = note = error = notice = null;
    const secrets = takeSecrets();
    if (secrets === null) return;
    busy = true;
    try {
      const u = await session.api.post<User>(`users/${resetting.id}/password`, secrets);
      note = `Password of ${u.username} set. Its sessions were ended, a lock-out is lifted, and it must choose a new password at the next sign-in.`;
      resetting = null;
      clearForm();
      await load();
    } catch (err) {
      failed(err);
    } finally {
      busy = false;
    }
  }

  async function setDisabled(u: User, disabled: boolean) {
    if (busy) return;
    busy = true;
    note = error = notice = null;
    try {
      const res = await session.api.post<User>(`users/${u.id}/${disabled ? 'disable' : 'enable'}`);
      note = disabled ? `Account ${u.username} disabled; its sessions were ended.` : `Account ${u.username} enabled.`;
      notice = res.notice ?? null;
    } catch (err) {
      if (!quiet(err)) error = errorText(err);
    } finally {
      busy = false;
      await load();
    }
  }

  async function unlock() {
    if (!unlocking) return;
    busy = true;
    unlockError = null;
    try {
      await session.api.post(`users/${unlocking.id}/unlock`);
      note = `Account ${unlocking.username} unlocked.`;
      notice = null;
      unlocking = null;
      await load();
    } catch (err) {
      unlockError = errorText(err);
    } finally {
      busy = false;
    }
  }

  async function remove() {
    if (!removing) return;
    busy = true;
    removeError = null;
    try {
      await session.api.request('DELETE', `users/${removing.id}`);
      note = `Account ${removing.username} deleted.`;
      removing = null;
      await load();
    } catch (err) {
      removeError = errorText(err);
    } finally {
      busy = false;
    }
  }
</script>

{#snippet passwordFields(prefix: string)}
  <Field id="{prefix}-password" label="Password" error={errors.password} hint="{hint.text} The account must replace it at its next sign-in.">
    {#snippet children(a)}<input {...a} type="password" name="new-password" autocomplete="new-password" bind:value={password} />{/snippet}
  </Field>
  <Field id="{prefix}-repeat" label="Password again" error={errors.repeat}>
    {#snippet children(a)}<input {...a} type="password" name="new-password-repeat" autocomplete="new-password" bind:value={repeat} />{/snippet}
  </Field>
  <fieldset class="adm-group">
    <legend>Confirm that it is you</legend>
    <div class="adm-form">
      <Field id="{prefix}-own" label="Your own password" error={errors.own}>
        {#snippet children(a)}<input {...a} type="password" name="current-password" autocomplete="current-password" bind:value={ownPassword} />{/snippet}
      </Field>
      {#if withCode}
        <Field id="{prefix}-own-code" label="Code from your authenticator app" error={errors.own_code}>
          {#snippet children(a)}
            <input {...a} class="adm-code" type="text" name="code" inputmode="numeric" pattern="[0-9 ]*" maxlength="12" autocomplete="one-time-code" bind:value={ownCode} />
          {/snippet}
        </Field>
      {/if}
    </div>
  </fieldset>
{/snippet}

<div class="adm-head">
  <h1>Users</h1>
  {#if !creating}
    <button class="adm-btn" type="button" onclick={() => ((creating = true), (resetting = null), clearForm())} data-testid="user-add">Add account</button>
  {/if}
</div>
{#if loadError}<p class="adm-msg" data-kind="error" role="alert">{loadError}</p>{/if}
{#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="users-note">{note}</p>{/if}
{#if notice}<p class="adm-msg" data-kind="warn" role="status" data-testid="users-notice">{notice}</p>{/if}
{#if error}<p class="adm-msg" data-kind="error" role="alert" data-testid="users-error">{error}</p>{/if}

{#if creating}
  <section class="adm-panel" aria-labelledby="usr-h-new">
    <h2 id="usr-h-new">New account</h2>
    <p class="adm-muted">Every account is an administrator.</p>
    {#if formError}<p class="adm-msg" data-kind="error" role="alert" data-testid="user-form-error">{formError}</p>{/if}
    <form class="adm-form" method="post" onsubmit={create} data-testid="user-form" novalidate>
      <Field id="usr-username" label="Username" error={errors.username} hint="Letters, digits, '.', '_' and '-'.">
        {#snippet children(a)}<input {...a} type="text" name="new-username" autocomplete="off" autocapitalize="none" spellcheck="false" bind:value={username} />{/snippet}
      </Field>
      {@render passwordFields('usr')}
      <div class="adm-actions">
        <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Creating…' : 'Create account'}</button>
        <button class="adm-btn" data-kind="plain" type="button" onclick={() => ((creating = false), clearForm())}>Cancel</button>
      </div>
    </form>
  </section>
{/if}

{#if resetting}
  <section class="adm-panel" aria-labelledby="usr-h-pw">
    <h2 id="usr-h-pw">Set the password of {resetting.username}</h2>
    {#if formError}<p class="adm-msg" data-kind="error" role="alert" data-testid="user-form-error">{formError}</p>{/if}
    <form class="adm-form" method="post" onsubmit={setPassword} data-testid="user-password-form" novalidate>
      {@render passwordFields('usrpw')}
      <div class="adm-actions">
        <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Saving…' : 'Set password'}</button>
        <button class="adm-btn" data-kind="plain" type="button" onclick={() => ((resetting = null), clearForm())}>Cancel</button>
      </div>
    </form>
  </section>
{/if}

{#if users}
  <p class="adm-msg" data-kind="info">
    Locked: too many failed sign-ins in a row. Unlocking, or setting a new password, lifts it; enabling does not.
  </p>
  <div class="adm-table-wrap">
    <table class="adm-table" data-stack data-testid="users-table">
      <thead><tr><th>Username</th><th>State</th><th>Two-factor</th><th>Created</th><th>Actions</th></tr></thead>
      <tbody>
        {#each users as u (u.id)}
          <tr data-testid="user-row-{u.username}">
            <td data-head>{u.username}{u.username === me ? ' (you)' : ''}</td>
            <td data-label="State">
              {#if u.disabled}<span class="adm-tag" data-kind="bad">disabled</span>{:else}<span class="adm-tag" data-kind="ok">enabled</span>{/if}
              {#if u.locked}<span class="adm-tag" data-kind="bad" data-testid="user-locked">locked</span>{/if}
              {#if u.must_change_password}<span class="adm-tag" data-kind="warn">must change password</span>{/if}
            </td>
            <td data-label="Two-factor">{u.totp_enabled ? 'on' : 'off'}</td>
            <td data-label="Created">{showTime(u.created_at)} <span class="adm-muted">local</span></td>
            <td data-label="Actions">
              <span class="adm-row-actions">
                {#if u.disabled}
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => setDisabled(u, false)} aria-label="Enable {u.username}">Enable</button>
                {:else}
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => setDisabled(u, true)} aria-label="Disable {u.username}">Disable</button>
                {/if}
                {#if u.locked}
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => ((unlocking = u), (unlockError = null))} aria-label="Unlock {u.username}">Unlock</button>
                {/if}
                <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => ((resetting = u), (creating = false), clearForm())} aria-label="Set password of {u.username}">Set password</button>
                <button class="adm-btn" data-kind="danger" data-size="small" type="button" disabled={busy} onclick={() => ((removing = u), (removeError = null))} aria-label="Delete {u.username}">Delete</button>
              </span>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

<Confirm
  open={unlocking !== null}
  title="Unlock the account {unlocking?.username}?"
  confirmLabel="Unlock account"
  {busy}
  error={unlockError}
  onconfirm={unlock}
  oncancel={() => (unlocking = null)}
>
  <p>
    It was locked after too many failed sign-ins in a row. Unlocking lets it sign in again with its current password and
    resets the count. If the attempts were not its owner's, set a new password instead.
  </p>
</Confirm>

<Confirm
  open={removing !== null}
  title="Delete the account {removing?.username}?"
  confirmLabel="Delete account"
  danger
  {busy}
  error={removeError}
  onconfirm={remove}
  oncancel={() => (removing = null)}
>
  <p>Its sessions end and it can no longer sign in. Its entries in the audit log stay.</p>
</Confirm>
