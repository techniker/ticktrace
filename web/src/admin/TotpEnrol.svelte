<script lang="ts">
  // Two-factor enrolment: confirm the password, add the key to an
  // authenticator app (QR code or typed), prove it with a code, then note
  // the recovery codes. The key and the recovery codes are shown once: they
  // live in this component only and are dropped when it goes away. The
  // password is kept for the second request of the same enrolment (the
  // server asks for it again) and dropped with the rest.
  //
  // The recovery codes are shown by RecoveryCodes, which holds back leaving
  // while they are on screen.
  import { onDestroy, onMount, tick } from 'svelte';
  import RecoveryCodes from './RecoveryCodes.svelte';
  import { ApiError } from './client';
  import { cleanTotpCode } from './forms';
  import { checkEnrolment, groupSecret, type Enrolment } from './otpauth';
  import Qr from './Qr.svelte';
  import { errorText, session } from './session.svelte';

  type Step = 'password' | 'scan' | 'codes';

  let {
    ondone,
    oncancel,
    onstep,
    restarted = false,
  }: {
    ondone: () => void;
    oncancel: () => void;
    /** Told about every step, the first included. */
    onstep?: (step: Step) => void;
    /** The set-up was reset because the password changed meanwhile. */
    restarted?: boolean;
  } = $props();

  let step = $state<Step>('password');
  let password = $state('');
  let code = $state('');
  let secret = $state('');
  let uri = $state('');
  let enrolment = $state<Enrolment | null>(null);
  let recoveryCodes = $state<string[]>([]);
  let rejected = $state(false);
  let busy = $state(false);
  let error = $state<string | null>(null);
  let heading = $state<HTMLElement | null>(null);

  function wipe() {
    password = code = secret = uri = '';
    enrolment = null;
    recoveryCodes = [];
  }

  onMount(() => onstep?.(step));
  onDestroy(wipe);

  function go(next: Step) {
    step = next;
    error = null;
    rejected = false;
    onstep?.(next);
    void tick().then(() => heading?.focus());
  }

  async function start(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    busy = true;
    error = null;
    rejected = false;
    try {
      const res = await session.api.post<{ secret: string; otpauth_uri: string }>('totp/enrol/start', { password });
      secret = res.secret;
      uri = res.otpauth_uri;
      enrolment = checkEnrolment(uri, secret);
      go('scan');
    } catch (err) {
      password = '';
      error = errorText(err);
      rejected = err instanceof ApiError && err.kind === 'credentials';
    } finally {
      busy = false;
    }
  }

  async function confirm(e: SubmitEvent) {
    e.preventDefault();
    if (busy) return;
    busy = true;
    error = null;
    rejected = false;
    const c = cleanTotpCode(code);
    code = '';
    try {
      const res = await session.api.post<{ recovery_codes: string[] }>('totp/enrol/confirm', { password, code: c });
      const codes = res.recovery_codes;
      wipe();
      recoveryCodes = codes;
      go('codes');
      // Two-factor authentication is on from here: bring the account state
      // up to date now, not when this view is closed. The codes stay on
      // screen whatever this request does.
      void session.loadMe().catch(() => {});
    } catch (err) {
      rejected = err instanceof ApiError && err.kind === 'credentials';
      error =
        err instanceof ApiError && err.kind === 'credentials'
          ? 'That code was not accepted. Wait for the next one and try again.'
          : errorText(err);
    } finally {
      busy = false;
    }
  }

  function finish() {
    wipe();
    ondone();
  }

  function cancel() {
    wipe();
    oncancel();
  }
</script>

<div data-testid="totp-enrol" data-step={step}>
  {#if step === 'password'}
    <h2 tabindex="-1" bind:this={heading}>Set up two-factor authentication</h2>
    <p class="adm-muted">Confirm your password to start. You need an authenticator app on your phone or computer.</p>
    {#if restarted}
      <p class="adm-msg" data-kind="warn" role="status" data-testid="totp-restarted">
        Your password changed, so the set-up starts again. Use the new password.
      </p>
    {/if}
    {#if error}<p class="adm-msg" id="adm-enrol-error" data-kind="error" role="alert" data-testid="totp-error">{error}</p>{/if}
    <form class="adm-form" method="post" onsubmit={start}>
      <input class="adm-offscreen" type="text" name="username" autocomplete="username" value={session.me?.username ?? ''} readonly tabindex="-1" aria-hidden="true" />
      <div class="adm-field">
        <label for="adm-enrol-password">Password</label>
        <input
          id="adm-enrol-password"
          name="password"
          type="password"
          autocomplete="current-password"
          aria-invalid={rejected ? 'true' : undefined}
          aria-describedby={rejected ? 'adm-enrol-error' : undefined}
          required
          bind:value={password}
        />
      </div>
      <div class="adm-actions">
        <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Continue'}</button>
        <button class="adm-btn" data-kind="plain" type="button" onclick={cancel}>Cancel</button>
      </div>
    </form>
  {:else if step === 'scan'}
    <h2 tabindex="-1" bind:this={heading}>Add the key to your authenticator app</h2>
    {#if enrolment?.ok}
      <div class="scan">
        <Qr text={uri} label="QR code with the key for the authenticator app" />
        <div>
          <p>Scan the code with the app, or type the key in by hand.</p>
          <dl class="adm-facts">
            <dt>Account</dt>
            <dd>{enrolment.key.account}</dd>
            <dt>Issuer</dt>
            <dd>{enrolment.key.issuer}</dd>
            <dt>Key</dt>
            <dd class="key" data-testid="totp-secret">{groupSecret(secret)}</dd>
            <dt>Type</dt>
            <dd>Time-based, 6 digits, 30 s</dd>
          </dl>
          <p class="adm-hint">The key is shown this once. Anyone who has it can produce your codes.</p>
        </div>
      </div>
    {:else if enrolment}
      <p class="adm-msg" data-kind="error" role="alert">{enrolment.error}</p>
    {/if}
    {#if error}<p class="adm-msg" id="adm-enrol-error" data-kind="error" role="alert" data-testid="totp-error">{error}</p>{/if}
    {#if enrolment?.ok}
      <form class="adm-form" method="post" onsubmit={confirm}>
        <div class="adm-field">
          <label for="adm-enrol-code">Code the app shows now</label>
          <input
            id="adm-enrol-code"
            class="adm-code"
            name="code"
            type="text"
            inputmode="numeric"
            pattern="[0-9 ]*"
            maxlength="12"
            autocomplete="one-time-code"
            aria-invalid={rejected ? 'true' : undefined}
            aria-describedby={rejected ? 'adm-enrol-error' : undefined}
            required
            bind:value={code}
          />
        </div>
        <div class="adm-actions">
          <button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Checking…' : 'Turn on'}</button>
          <button class="adm-btn" data-kind="plain" type="button" onclick={cancel}>Cancel</button>
        </div>
      </form>
    {:else}
      <div class="adm-actions">
        <button class="adm-btn" data-kind="plain" type="button" onclick={cancel}>Back</button>
      </div>
    {/if}
  {:else}
    <RecoveryCodes codes={recoveryCodes} title="Two-factor authentication is on. Keep these recovery codes" onclose={finish} />
  {/if}
</div>

<style>
  h2:focus {
    outline: none;
  }
  .scan {
    display: flex;
    flex-wrap: wrap;
    gap: 1.25rem 2rem;
    align-items: flex-start;
    margin-bottom: 1.25rem;
  }
  .scan > div {
    flex: 1 1 16rem;
    min-width: 0;
  }
  .key {
    font-weight: 600;
    letter-spacing: 0.04em;
    user-select: all;
  }
</style>
