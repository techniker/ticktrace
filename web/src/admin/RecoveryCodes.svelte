<script lang="ts">
  // Recovery codes, shown once. While they show, leaving is held back: links
  // and the sign-out button ask first ("You will not see these codes
  // again"), and so does the browser on reload or close. The view ends with
  // "I saved them". The codes belong to the caller, which drops them in
  // onclose; nothing is kept here.
  import { onDestroy, onMount, tick } from 'svelte';
  import { setLeaveGuard } from '../router.svelte';

  let { codes, title, onclose }: { codes: string[]; title: string; onclose: () => void } = $props();

  // A leaving action waiting for the user's answer.
  let pendingLeave = $state<(() => void) | null>(null);
  let stayButton = $state<HTMLButtonElement | null>(null);
  let heading = $state<HTMLElement | null>(null);
  let copied = $state<'no' | 'yes' | 'failed'>('no');

  // The browser's own question on reload, close or leaving the site.
  function beforeUnload(e: BeforeUnloadEvent) {
    e.preventDefault();
  }
  function release() {
    setLeaveGuard(null);
    window.removeEventListener('beforeunload', beforeUnload);
    pendingLeave = null;
  }

  onMount(() => {
    setLeaveGuard((proceed) => {
      pendingLeave = proceed;
      void tick().then(() => stayButton?.focus());
    });
    window.addEventListener('beforeunload', beforeUnload);
    heading?.focus();
  });
  onDestroy(release);

  async function copy() {
    try {
      await navigator.clipboard.writeText(codes.join('\n'));
      copied = 'yes';
    } catch {
      copied = 'failed';
    }
  }

  function saved() {
    release();
    onclose();
  }

  function stay() {
    pendingLeave = null;
    void tick().then(() => heading?.focus());
  }

  function leaveAnyway() {
    const proceed = pendingLeave;
    release();
    onclose();
    proceed?.();
  }
</script>

<h2 tabindex="-1" bind:this={heading}>{title}</h2>
<p>
  Each code signs you in once when the authenticator app is not at hand. They are shown this once: store them somewhere
  safe, away from your password.
</p>
<ol class="codes" data-testid="recovery-codes">
  {#each codes as c (c)}
    <li>{c}</li>
  {/each}
</ol>
<div class="adm-actions">
  <button class="adm-btn" data-kind="plain" type="button" onclick={copy}>Copy all</button>
  <span class="adm-hint" role="status">
    {#if copied === 'yes'}Copied.{:else if copied === 'failed'}Copying was refused; select the codes and copy them by hand.{/if}
  </span>
</div>
{#if pendingLeave}
  <div class="adm-msg leave" data-kind="warn" role="alertdialog" aria-labelledby="adm-leave-title" data-testid="recovery-leave">
    <p id="adm-leave-title"><b>You will not see these codes again.</b> Leave without saving them?</p>
    <div class="adm-actions">
      <button class="adm-btn" type="button" onclick={stay} bind:this={stayButton}>Stay</button>
      <button class="adm-btn" data-kind="danger" type="button" onclick={leaveAnyway}>Leave without the codes</button>
    </div>
  </div>
{/if}
<div class="adm-actions done">
  <button class="adm-btn" type="button" onclick={saved} data-testid="recovery-saved">I saved them</button>
</div>

<style>
  h2:focus {
    outline: none;
  }
  .codes {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(17rem, 1fr));
    gap: 0.35rem 2rem;
    margin: 0 0 1rem;
    padding: 1rem 1rem 1rem 3rem;
    border: 1px solid var(--rule);
    background: var(--bg);
    max-width: 44rem;
  }
  .codes li {
    padding-left: 0.25rem;
    color: var(--text);
    user-select: all;
    overflow-wrap: anywhere;
  }
  .codes li::marker {
    color: var(--text-muted);
  }
  .done {
    margin-top: 1.25rem;
  }
  .leave {
    margin: 1.25rem 0 0;
    color: var(--text);
  }
</style>
