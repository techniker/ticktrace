<script lang="ts">
  // Shown instead of everything else while the account's password must be
  // changed (a new account, or after a reset): the server refuses every
  // other request until then.
  import PasswordChange from './PasswordChange.svelte';
  import { session } from './session.svelte';
</script>

<div class="adm-gate" data-testid="admin-forced-change">
  <h1>Choose a new password</h1>
  <p class="adm-muted">
    The password of <b>{session.me?.username}</b> was set by someone else or at installation. Replace it before you go on.
  </p>
  <PasswordChange
    username={session.me?.username ?? ''}
    idPrefix="adm-forced"
    submitLabel="Set password and continue"
    onchange={(current, next) => session.changePassword(current, next)}
  />
  <p class="adm-hint">
    <button class="adm-link" type="button" onclick={() => void session.logout()}>Sign out</button>
  </p>
</div>
