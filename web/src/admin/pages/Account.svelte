<script lang="ts">
  // The signed-in user's own account: password, two-factor authentication
  // and sessions.
  import { ApiError } from '../client';
  import { cleanTotpCode } from '../forms';
  import type { PageProps } from '../pages';
  import PasswordChange from '../PasswordChange.svelte';
  import RecoveryCodes from '../RecoveryCodes.svelte';
  import { errorText, session } from '../session.svelte';
  import TotpEnrol from '../TotpEnrol.svelte';

  let { rest: _rest }: PageProps = $props();
  const me = $derived(session.me);

  let enrolling = $state(false);
  // Where the set-up stands, and a counter that starts it afresh.
  let enrolStep = $state<'password' | 'scan' | 'codes'>('password');
  let enrolRun = $state(0);
  let enrolRestarted = $state(false);

  function startEnrol() {
    enrolRestarted = false;
    enrolStep = 'password';
    enrolling = true;
    totpNote = null;
  }

  // A set-up in progress holds the old password (the server wants it again
  // with the confirming code), so a password change starts it over. Not once
  // the recovery codes are showing: the set-up is complete then.
  async function changePassword(current: string, next: string) {
    await session.changePassword(current, next);
    if (enrolling && enrolStep !== 'codes') {
      enrolRestarted = true;
      enrolRun++;
    }
  }
  let disabling = $state(false);
  let password = $state('');
  let code = $state('');
  let busy = $state(false);
  let totpError = $state<string | null>(null);
  // The server does not say whether the password or the code was wrong: both fields are marked.
  let totpRejected = $state(false);
  let totpNote = $state<string | null>(null);
  let sessionsNote = $state<string | null>(null);
  let sessionsError = $state<string | null>(null);

  // New recovery codes (password and a current code): the old ones stop
  // working, the new ones are shown once.
  let regen = $state<'closed' | 'form' | 'codes'>('closed');
  let newCodes = $state<string[]>([]);
  let regenError = $state<string | null>(null);
  let regenRejected = $state(false);

  function openRegen() {
    closeDisable();
    regen = 'form';
    regenError = null;
    regenRejected = false;
    totpNote = null;
  }

  async function regenerate(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    busy = true;
    regenError = null;
    regenRejected = false;
    const body = { password, code: cleanTotpCode(code) };
    password = code = '';
    try {
      newCodes = (await session.api.post<{ recovery_codes: string[] }>('recovery-codes/regenerate', body)).recovery_codes;
      regen = 'codes';
      void session.loadMe().catch(() => {});
    } catch (err) {
      regenError = errorText(err);
      regenRejected = err instanceof ApiError && err.kind === 'credentials';
    } finally {
      busy = false;
    }
  }

  function closeRegen() {
    newCodes = [];
    regen = 'closed';
    password = code = '';
  }

  function closeDisable() {
    disabling = false;
    password = code = '';
    totpError = null;
    totpRejected = false;
  }

  async function disable(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    busy = true;
    totpError = null;
    totpRejected = false;
    const body = { password, code: cleanTotpCode(code) };
    password = code = '';
    try {
      await session.api.post('totp/disable', body);
      await session.loadMe();
      closeDisable();
      totpNote = 'Two-factor authentication is off. Your other sessions were signed out.';
    } catch (err) {
      totpError = errorText(err);
      totpRejected = err instanceof ApiError && err.kind === 'credentials';
    } finally {
      busy = false;
    }
  }

  async function logoutOthers() {
    if (busy) return;
    busy = true;
    sessionsNote = sessionsError = null;
    try {
      const n = await session.logoutOthers();
      sessionsNote = n === 0 ? 'There were no other sessions.' : n === 1 ? '1 other session signed out.' : `${n} other sessions signed out.`;
    } catch (err) {
      if (!(err instanceof ApiError && err.kind === 'unauthorized')) sessionsError = errorText(err);
    } finally {
      busy = false;
    }
  }
</script>

<h1>Account</h1>

{#if me}
  <section class="adm-panel" aria-labelledby="acc-totp" data-testid="account-totp">
    {#if enrolling}
      {#key enrolRun}
        <TotpEnrol
          restarted={enrolRestarted}
          onstep={(s) => (enrolStep = s)}
          ondone={() => {
            enrolling = false;
            totpNote = null;
          }}
          oncancel={() => (enrolling = false)}
        />
      {/key}
    {:else if regen === 'codes'}
      <RecoveryCodes codes={newCodes} title="New recovery codes. The old ones no longer work" onclose={closeRegen} />
    {:else}
      <h2 id="acc-totp">Two-factor authentication</h2>
      {#if totpNote}<p class="adm-msg" data-kind="ok" role="status" data-testid="totp-note">{totpNote}</p>{/if}
      <dl class="adm-facts">
        <dt>Status</dt>
        <dd data-testid="totp-status">{me.totp_enabled ? 'On' : 'Off'}</dd>
        {#if me.totp_enabled && me.recovery_codes_left !== undefined}
          <dt>Unused recovery codes</dt>
          <dd data-testid="recovery-left">{me.recovery_codes_left}</dd>
        {/if}
      </dl>
      {#if !me.totp_enabled}
        <p class="adm-muted">
          With it on, signing in needs a code from an authenticator app as well as your password.
        </p>
        <div class="adm-actions">
          <button class="adm-btn" type="button" onclick={startEnrol}>Set up</button>
        </div>
      {:else if regen === 'form'}
        <p class="adm-muted">New recovery codes replace the ones you have; those stop working at once. This needs your password and a current code from the app.</p>
        {#if regenError}<p class="adm-msg" id="acc-regen-error" data-kind="error" role="alert" data-testid="regen-error">{regenError}</p>{/if}
        <form class="adm-form" method="post" onsubmit={regenerate} data-testid="regen-form">
          <input class="adm-offscreen" type="text" name="username" autocomplete="username" value={me.username} readonly tabindex="-1" aria-hidden="true" />
          <div class="adm-field">
            <label for="acc-regen-password">Password</label>
            <input
              id="acc-regen-password"
              name="password"
              type="password"
              autocomplete="current-password"
              aria-invalid={regenRejected ? 'true' : undefined}
              aria-describedby={regenRejected ? 'acc-regen-error' : undefined}
              required
              bind:value={password}
            />
          </div>
          <div class="adm-field">
            <label for="acc-regen-code">Code from your authenticator app</label>
            <input
              id="acc-regen-code"
              class="adm-code"
              name="code"
              type="text"
              inputmode="numeric"
              pattern="[0-9 ]*"
              maxlength="12"
              autocomplete="one-time-code"
              aria-invalid={regenRejected ? 'true' : undefined}
              aria-describedby={regenRejected ? 'acc-regen-error' : undefined}
              required
              bind:value={code}
            />
          </div>
          <div class="adm-actions">
            <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Make new recovery codes'}</button>
            <button class="adm-btn" data-kind="plain" type="button" onclick={closeRegen}>Cancel</button>
          </div>
        </form>
      {:else if !disabling}
        {#if me.recovery_codes_left === 0}
          <p class="adm-msg" data-kind="warn" data-testid="recovery-none">No recovery codes are left. Make new ones now.</p>
        {/if}
        <div class="adm-actions">
          <button class="adm-btn" data-kind="plain" type="button" onclick={openRegen} data-testid="regen-open">New recovery codes</button>
          <button class="adm-btn" data-kind="danger" type="button" onclick={() => ((disabling = true), (totpNote = null))}>Turn off</button>
        </div>
      {:else}
        <p class="adm-muted">Turning it off needs your password and a current code from the app.</p>
        {#if totpError}<p class="adm-msg" id="acc-off-error" data-kind="error" role="alert" data-testid="totp-error">{totpError}</p>{/if}
        <form class="adm-form" method="post" onsubmit={disable} data-testid="totp-disable-form">
          <input class="adm-offscreen" type="text" name="username" autocomplete="username" value={me.username} readonly tabindex="-1" aria-hidden="true" />
          <div class="adm-field">
            <label for="acc-off-password">Password</label>
            <input
              id="acc-off-password"
              name="password"
              type="password"
              autocomplete="current-password"
              aria-invalid={totpRejected ? 'true' : undefined}
              aria-describedby={totpRejected ? 'acc-off-error' : undefined}
              required
              bind:value={password}
            />
          </div>
          <div class="adm-field">
            <label for="acc-off-code">Code from your authenticator app</label>
            <input
              id="acc-off-code"
              class="adm-code"
              name="code"
              type="text"
              inputmode="numeric"
              pattern="[0-9 ]*"
              maxlength="12"
              autocomplete="one-time-code"
              aria-invalid={totpRejected ? 'true' : undefined}
              aria-describedby={totpRejected ? 'acc-off-error' : undefined}
              required
              bind:value={code}
            />
          </div>
          <div class="adm-actions">
            <button class="adm-btn" data-kind="danger" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Turn off'}</button>
            <button class="adm-btn" data-kind="plain" type="button" onclick={closeDisable}>Cancel</button>
          </div>
        </form>
      {/if}
    {/if}
  </section>

  <section class="adm-panel" aria-labelledby="acc-password" data-testid="account-password">
    <h2 id="acc-password">Password</h2>
    <p class="adm-muted">Changing it signs out your other sessions.</p>
    <PasswordChange username={me.username} idPrefix="acc-pw" onchange={changePassword} />
  </section>

  <section class="adm-panel" aria-labelledby="acc-sessions" data-testid="account-sessions">
    <h2 id="acc-sessions">Sessions</h2>
    <p class="adm-muted">
      A session ends after 30 minutes without activity and at the latest 12 hours after signing in. You can end the
      sessions on your other browsers and devices now.
    </p>
    {#if sessionsNote}<p class="adm-msg" data-kind="ok" role="status" data-testid="sessions-note">{sessionsNote}</p>{/if}
    {#if sessionsError}<p class="adm-msg" data-kind="error" role="alert">{sessionsError}</p>{/if}
    <div class="adm-actions">
      <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={logoutOthers}>Sign out other sessions</button>
    </div>
  </section>
{/if}
