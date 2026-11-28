<script lang="ts">
  // Loads the signal environment of a server (gnss-env) for the chosen
  // window, again every minute, and shows it (SignalEnvView). Nothing is
  // shown when the server has none or the group is private (404); a failed
  // refresh keeps the last data and says so.
  import { onMount } from 'svelte';
  import { fetchGnssEnv, type GnssEnv, type GnssWindow } from './api';
  import SignalEnvView from './SignalEnvView.svelte';

  let { serverId, now }: { serverId: number; now: number } = $props();

  const REFRESH_MS = 60_000;
  let env = $state.raw<GnssEnv | null>(null);
  let window = $state<GnssWindow>('1d');
  let failed = $state(false);
  let seq = 0;

  async function load() {
    const my = ++seq;
    try {
      const r = await fetchGnssEnv(serverId, window);
      if (my !== seq) return;
      env = r;
      failed = false;
    } catch (e) {
      if (my !== seq) return;
      console.error('signal environment unavailable', e);
      failed = true;
    }
  }

  onMount(() => {
    void load();
    const t = setInterval(() => void load(), REFRESH_MS);
    return () => clearInterval(t);
  });
</script>

{#if env}
  <div class="signal-row">
    {#if failed}<p class="note" data-kind="warn">The signal environment could not be refreshed; showing the last data received.</p>{/if}
    <SignalEnvView {env} bind:window {now} onwindow={() => void load()} />
  </div>
{/if}

<style>
  .signal-row {
    margin-top: var(--sp-6);
  }
</style>
