<script lang="ts">
  import type { PageProps } from '../pages';
  import { session } from '../session.svelte';

  let { rest: _rest }: PageProps = $props();
  const me = $derived(session.me);
</script>

<h1>Administration</h1>
{#if me}
  <dl class="adm-facts" data-testid="admin-overview">
    <dt>Signed in as</dt>
    <dd>{me.username}</dd>
    <dt>Two-factor authentication</dt>
    <dd data-testid="overview-totp">{me.totp_enabled ? 'On' : 'Off'}</dd>
  </dl>
  {#if !me.totp_enabled}
    <p class="adm-msg" data-kind="warn">
      This account signs in with a password alone. <a href="/admin/account">Set up two-factor authentication</a>.
    </p>
  {/if}
{/if}
