<script lang="ts">
  // Sign-in: the password step, then (with two-factor authentication on)
  // an authenticator code or a recovery code. Every failure reads the same,
  // as the server answers it: nothing here says which part was wrong.
  import { tick } from 'svelte';
  import { ApiError } from './client';
  import { cleanRecoveryCode, cleanTotpCode, needsHttps } from './forms';
  import { errorText, session } from './session.svelte';

  let username = $state('');
  let password = $state('');
  let code = $state('');
  let useRecovery = $state(false);
  let busy = $state(false);
  let error = $state<string | null>(null);
  // True when the error is about what was typed (wrong password or code),
  // as opposed to the connection or a rate limit: the field is then marked.
  let rejected = $state(false);

  let first = $state<HTMLInputElement | null>(null);
  let passwordField = $state<HTMLInputElement | null>(null);
  const insecure = needsHttps(location.protocol, location.hostname);
  const errorId = 'adm-login-error';
  const describedBy = $derived(rejected ? errorId : undefined);
  const invalid = $derived(rejected ? 'true' : undefined);
  const step = $derived(session.phase === 'totp' ? (useRecovery ? 'recovery' : 'code') : 'password');

  // Each step starts with the cursor in its first field.
  $effect(() => {
    void step;
    void tick().then(() => first?.focus());
  });

  async function run(action: () => Promise<void>) {
    if (busy) return;
    busy = true;
    error = null;
    rejected = false;
    try {
      await action();
    } catch (e) {
      error = errorText(e);
      rejected = e instanceof ApiError && e.kind === 'credentials';
      // Back to the field to retype: the password, or the code.
      void tick().then(() => (step === 'password' ? passwordField : first)?.focus());
    } finally {
      busy = false;
    }
  }

  function signIn(e: SubmitEvent) {
    e.preventDefault();
    const pw = password;
    password = '';
    void run(() => session.login(username.trim(), pw));
  }

  function sendCode(e: SubmitEvent) {
    e.preventDefault();
    const c = code;
    code = '';
    void run(() => (useRecovery ? session.submitRecovery(cleanRecoveryCode(c)) : session.submitTotp(cleanTotpCode(c))));
  }

  function switchKind() {
    useRecovery = !useRecovery;
    code = '';
    error = null;
    rejected = false;
  }

  function startAgain() {
    code = '';
    useRecovery = false;
    void run(() => session.cancelSignIn());
  }
</script>

<div class="adm-gate" data-testid="admin-login" data-step={step}>
  <h1>{step === 'password' ? 'Sign in' : 'Two-factor authentication'}</h1>

  {#if session.notice}
    <p class="adm-msg" role="status" data-testid="admin-notice">{session.notice}</p>
  {/if}
  {#if insecure}
    <p class="adm-msg" data-kind="warn" role="status" data-testid="admin-needs-https">
      The admin area needs HTTPS. This page was opened over plain HTTP, where the browser drops the session cookie, so
      signing in will not work. Use the HTTPS address of this installation.
    </p>
  {/if}
  {#if error}
    <p class="adm-msg" id={errorId} data-kind="error" role="alert" data-testid="admin-error">{error}</p>
  {/if}

  {#if step === 'password'}
    <form class="adm-form" method="post" onsubmit={signIn}>
      <div class="adm-field">
        <label for="adm-username">Username</label>
        <input
          id="adm-username"
          name="username"
          type="text"
          autocomplete="username"
          autocapitalize="none"
          autocorrect="off"
          spellcheck="false"
          required
          bind:value={username}
          bind:this={first}
        />
      </div>
      <div class="adm-field">
        <label for="adm-password">Password</label>
        <input
          id="adm-password"
          name="password"
          type="password"
          autocomplete="current-password"
          aria-invalid={invalid}
          aria-describedby={describedBy}
          required
          bind:value={password}
          bind:this={passwordField}
        />
      </div>
      <div class="adm-actions">
        <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Signing in…' : 'Sign in'}</button>
      </div>
    </form>
  {:else}
    <form class="adm-form" method="post" onsubmit={sendCode}>
      {#if step === 'code'}
        <div class="adm-field">
          <label for="adm-code">Code from your authenticator app</label>
          <input
            id="adm-code"
            class="adm-code"
            name="code"
            type="text"
            inputmode="numeric"
            pattern="[0-9 ]*"
            maxlength="12"
            autocomplete="one-time-code"
            aria-invalid={invalid}
            aria-describedby={describedBy}
            required
            bind:value={code}
            bind:this={first}
          />
        </div>
      {:else}
        <div class="adm-field">
          <label for="adm-recovery">Recovery code</label>
          <input
            id="adm-recovery"
            name="recovery-code"
            type="text"
            autocomplete="off"
            autocapitalize="characters"
            autocorrect="off"
            spellcheck="false"
            aria-invalid={invalid}
            aria-describedby={rejected ? `adm-recovery-hint ${errorId}` : 'adm-recovery-hint'}
            required
            bind:value={code}
            bind:this={first}
          />
          <p class="adm-hint" id="adm-recovery-hint">Each recovery code works once.</p>
        </div>
      {/if}
      <div class="adm-actions">
        <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Continue'}</button>
        <button class="adm-link" type="button" onclick={switchKind} data-testid="admin-switch-factor">
          {step === 'code' ? 'Use a recovery code' : 'Use the authenticator app'}
        </button>
      </div>
      <p class="adm-hint">
        <button class="adm-link" type="button" onclick={startAgain}>Start again with another account</button>
      </p>
    </form>
  {/if}
</div>
