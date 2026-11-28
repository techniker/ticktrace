<script lang="ts">
  // Measurement health: what the measurements rest on (the host clock, where
  // timestamps are taken, the network mode) and what went wrong lately.
  import { ApiError } from '../client';
  import Confirm from '../Confirm.svelte';
  import { showTime, type Health } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, session } from '../session.svelte';
  import { showNs } from '../units';

  let { rest: _rest }: PageProps = $props();

  let health = $state<Health | null>(null);
  let error = $state<string | null>(null);
  let note = $state<string | null>(null);
  let busy = $state(false);
  let resetting = $state<{ id: number; label: string } | null>(null);
  let resetError = $state<string | null>(null);

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';

  async function load() {
    busy = true;
    error = null;
    try {
      health = await session.api.get<Health>('health');
    } catch (e) {
      if (!quiet(e)) error = errorText(e);
    } finally {
      busy = false;
    }
  }
  $effect(() => void load());

  async function resetRate() {
    if (!resetting) return;
    busy = true;
    resetError = null;
    try {
      await session.api.post(`servers/${resetting.id}/rate-reset`);
      note = `Back-off of ${resetting.label} reset: it is measured at its configured interval again.`;
      resetting = null;
      await load();
    } catch (e) {
      resetError = errorText(e);
    } finally {
      busy = false;
    }
  }

  const source = (s: string) => (s === 'kernel' ? 'kernel' : s === 'user' ? 'user space (fallback, less exact)' : 'no sample yet');
  const MODES: Record<string, string> = {
    host: 'host: the container shares the host’s network stack',
    isolated: 'isolated (bridge): packets pass a virtual network, timestamps are less exact',
    unknown: 'unknown',
  };
</script>

<div class="adm-head">
  <h1>Measurement health</h1>
  <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={load}>Refresh</button>
</div>
{#if error}<p class="adm-msg" data-kind="error" role="alert">{error}</p>{/if}
{#if note}<p class="adm-msg" data-kind="ok" role="status" data-testid="health-note">{note}</p>{/if}

{#if health}
  {@const hc = health.host_clock}
  {@const hw = health.hardware_timestamping}
  <div class="adm-grid">
  <section class="adm-panel" aria-labelledby="hl-h-clock" data-testid="health-clock">
    <h2 id="hl-h-clock">Host clock</h2>
    {#if hc.available}
      <dl class="adm-facts">
        <dt>Synchronised</dt>
        <dd>{#if hc.synced}<span class="adm-tag" data-kind="ok">yes</span>{:else}<span class="adm-tag" data-kind="bad">no</span>{/if}</dd>
        <dt>Read at</dt>
        <dd>{showTime(hc.at)}</dd>
        <dt>Maximum error</dt>
        <dd>{hc.maxerror_us} µs</dd>
        <dt>Estimated error</dt>
        <dd>{hc.esterror_us} µs</dd>
        <dt>Offset being corrected</dt>
        <dd>{showNs(hc.offset_ns)}</dd>
        <dt>Frequency correction</dt>
        <dd>{hc.freq_ppb} ppb</dd>
        <dt>TAI − UTC</dt>
        <dd>{hc.tai} s</dd>
        <dt>Kernel status bits</dt>
        <dd>0x{hc.status.toString(16).padStart(4, '0')}</dd>
      </dl>
    {:else}
      <p class="adm-msg" data-kind="warn" role="status" data-testid="health-clock-unavailable">
        The host clock state cannot be read on this system. Offsets are still measured against it, but nothing here says
        how good it is.
      </p>
    {/if}
  </section>

  <section class="adm-panel" aria-labelledby="hl-h-ts" data-testid="health-timestamping">
    <h2 id="hl-h-ts">Timestamps and network</h2>
    <dl class="adm-facts">
      <dt>Transmit timestamp (T1)</dt>
      <dd>{source(health.timestamping.tx)}</dd>
      <dt>Receive timestamp (T4)</dt>
      <dd>{source(health.timestamping.rx)}</dd>
      <dt>Network mode</dt>
      <dd data-testid="health-network-mode">{MODES[health.network_mode] ?? health.network_mode}</dd>
      <dt>Interface</dt>
      <dd>{health.interface || '–'}</dd>
      <dt>NIC hardware timestamping</dt>
      <dd data-testid="health-hwts">
        {hw.status} — {hw.note}
        {#if hw.detail}<br /><span class="adm-muted">{hw.interface ? `${hw.interface}: ` : ''}{hw.detail}</span>{/if}
      </dd>
    </dl>
  </section>

  </div>
  <div class="adm-grid" data-cols={(health.backed_off ?? []).length + (health.kod_events ?? []).length + (health.snmp_errors ?? []).length === 0 ? '3' : '1'}>
  <section class="adm-panel" aria-labelledby="hl-h-backoff" data-testid="health-backoff">
    <h2 id="hl-h-backoff">Servers under back-off</h2>
    {#if (health.backed_off ?? []).length === 0}
      <p class="adm-muted">None. No server asked us to slow down or refused our requests.</p>
    {:else}
      <div class="adm-table-wrap">
        <table class="adm-table" data-stack>
          <thead><tr><th>Server</th><th>State</th><th class="num">Back-off</th><th class="num">Measured every</th><th></th></tr></thead>
          <tbody>
            {#each health.backed_off ?? [] as b (b.id)}
              <tr>
                <td data-head><a href="/admin/servers/{b.id}">{b.label}</a></td>
                <td data-label="State">{b.state}</td>
                <td class="num" data-label="Back-off">×{b.backoff_mult}</td>
                <td class="num" data-label="Measured every">{b.effective_interval_s} s</td>
                <td>
                  <button class="adm-btn" data-kind="plain" data-size="small" type="button" disabled={busy} onclick={() => ((resetting = b), (resetError = null))} aria-label="Reset the back-off of {b.label}">
                    Reset back-off
                  </button>
                </td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section class="adm-panel" aria-labelledby="hl-h-kod" data-testid="health-kod">
    <h2 id="hl-h-kod">Recent kiss-o'-death answers</h2>
    {#if (health.kod_events ?? []).length === 0}
      <p class="adm-muted">None recorded.</p>
    {:else}
      <div class="adm-table-wrap">
        <table class="adm-table" data-stack>
          <thead><tr><th>Time</th><th>Server</th><th>Kiss code</th></tr></thead>
          <tbody>
            {#each health.kod_events ?? [] as k, i (i)}
              <tr><td data-label="Time">{showTime(k.time)}</td><td data-label="Server"><a href="/admin/servers/{k.server_id}">{k.label}</a></td><td data-label="Kiss code">{k.kiss}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>

  <section class="adm-panel" aria-labelledby="hl-h-snmp" data-testid="health-snmp">
    <h2 id="hl-h-snmp">Recent SNMP errors</h2>
    {#if (health.snmp_errors ?? []).length === 0}
      <p class="adm-muted">None recorded.</p>
    {:else}
      <div class="adm-table-wrap">
        <table class="adm-table" data-stack>
          <thead><tr><th>Time</th><th>Server</th><th>Error</th></tr></thead>
          <tbody>
            {#each health.snmp_errors ?? [] as s, i (i)}
              <tr><td data-label="Time">{showTime(s.time)}</td><td data-label="Server"><a href="/admin/servers/{s.server_id}">{s.label}</a></td><td class="wrap" data-label="Error">{s.error}</td></tr>
            {/each}
          </tbody>
        </table>
      </div>
    {/if}
  </section>
  </div>
{:else if !error}
  <p class="adm-muted" role="status">Loading…</p>
{/if}

<Confirm
  open={resetting !== null}
  title="Reset the back-off of {resetting?.label}?"
  confirmLabel="Reset back-off"
  {busy}
  error={resetError}
  onconfirm={resetRate}
  oncancel={() => (resetting = null)}
>
  <p>
    The server asked for fewer requests (RATE). Resetting measures it at its configured interval again. Do this only when
    you know the cause is gone; otherwise it will ask again.
  </p>
</Confirm>
