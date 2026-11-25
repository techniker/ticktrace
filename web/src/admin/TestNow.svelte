<script lang="ts">
  // "Test now": one NTP burst and one SNMP poll of this server, run by the
  // monitor host on request. The result is shown as it came, failures
  // included; nothing is stored.
  import { type Server, type TestResult } from './manage';
  import { errorText, session } from './session.svelte';
  import { durationText, showNs } from './units';

  let { server }: { server: Server } = $props();

  let result = $state<TestResult | null>(null);
  let error = $state<string | null>(null);
  let busy = $state(false);

  async function run() {
    if (busy) return;
    busy = true;
    error = null;
    result = null;
    try {
      // The test may run longer than an ordinary request.
      result = await session.api.post<TestResult>(`servers/${server.id}/test`, undefined, { timeoutMs: 90_000 });
    } catch (err) {
      error = errorText(err);
    } finally {
      busy = false;
    }
  }

  const requests = $derived(result?.ntp?.requests ?? []);
  const values = $derived([...(result?.snmp?.states ?? []), ...(result?.snmp?.metrics ?? [])]);
  const answered = $derived(requests.filter((r) => r.offset_ns !== null).length);
</script>

<p class="adm-muted">
  Sends one burst of NTP requests and, if SNMP is set up, one SNMP poll to {server.host} from the monitor host, and
  shows what came back. It is written to the audit log.
</p>
<div class="adm-actions">
  <button class="adm-btn" data-kind="plain" type="button" disabled={busy} onclick={run} data-testid="test-now">
    {busy ? 'Testing…' : 'Test now'}
  </button>
</div>

{#if error}<p class="adm-msg result" data-kind="error" role="alert" data-testid="test-error">{error}</p>{/if}

{#if result}
  <div class="result" data-testid="test-result">
    {#if result.warning}<p class="adm-msg" data-kind="warn" role="status" data-testid="test-warning">{result.warning}</p>{/if}

    <h3>NTP</h3>
    {#if result.ntp}
      {#if result.ntp.error}
        <p class="adm-msg" data-kind="error" role="alert" data-testid="test-ntp-error">NTP failed: {result.ntp.error}</p>
      {:else if answered === 0}
        <p class="adm-msg" data-kind="error" role="alert" data-testid="test-ntp-error">NTP failed: no usable answer.</p>
      {:else}
        <p class="adm-msg" data-kind="ok" role="status" data-testid="test-ntp-ok">
          {answered} of {requests.length} requests answered{result.ntp.best >= 0 ? `; request ${result.ntp.best + 1} selected` : ''}.
        </p>
      {/if}
      <dl class="adm-facts">
        <dt>Address</dt>
        <dd data-testid="test-ntp-addr">{result.ntp.addr || '–'}</dd>
        {#if result.ntp.kiss}
          <dt>Kiss code</dt>
          <dd>{result.ntp.kiss} (shown only; this test changes no back-off)</dd>
        {/if}
      </dl>
      {#if requests.length > 0}
        <div class="adm-table-wrap">
          <table class="adm-table" data-testid="test-ntp-requests">
            <thead>
              <tr>
                <th>#</th><th class="num">Offset</th><th class="num">Delay</th><th class="num">± u</th><th>Stratum</th><th>Ref ID</th>
                <th class="num">Root delay</th><th class="num">Root disp.</th><th>Timestamps</th><th>Outcome</th>
              </tr>
            </thead>
            <tbody>
              {#each requests as r, i (i)}
                <tr data-best={i === result.ntp.best}>
                  <td>{i + 1}{i === result.ntp.best ? ' *' : ''}</td>
                  <td class="num">{showNs(r.offset_ns)}</td>
                  <td class="num">{showNs(r.delay_ns)}</td>
                  <td class="num">{showNs(r.uncertainty_ns)}</td>
                  <td>{r.stratum ?? '–'}{r.unsync ? ' (unsynchronised)' : ''}</td>
                  <td>{r.refid || '–'}</td>
                  <td class="num">{showNs(r.root_delay_ns)}</td>
                  <td class="num">{showNs(r.root_disp_ns)}</td>
                  <td>{r.tx_src || '–'} / {r.rx_src || '–'}</td>
                  <td>{r.reject ? `rejected: ${r.reject}` : r.kiss ? `kiss ${r.kiss}` : r.offset_ns === null ? 'no answer' : 'ok'}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        <p class="adm-hint">* selected request (lowest delay). Timestamps: where T1 / T4 were taken (kernel or user).</p>
      {/if}
    {:else}
      <p class="adm-msg" data-kind="error" role="alert" data-testid="test-ntp-error">No NTP result came back.</p>
    {/if}

    <h3>SNMP</h3>
    {#if result.snmp_status === 'not configured'}
      <p class="adm-muted" data-testid="test-snmp-status">Not configured for this server: nothing was polled.</p>
    {:else if result.snmp_status === 'unavailable'}
      <p class="adm-msg" data-kind="warn" role="status" data-testid="test-snmp-status">SNMP polling is unavailable on this instance: nothing was polled.</p>
    {:else if result.snmp}
      {#if result.snmp.ok}
        <p class="adm-msg" data-kind="ok" role="status" data-testid="test-snmp-status">
          Polled in {durationText(result.snmp.duration_ns)}; profile {result.snmp.profile || 'unknown'}.
        </p>
      {:else}
        <p class="adm-msg" data-kind="error" role="alert" data-testid="test-snmp-error">SNMP failed: {result.snmp.error || 'no answer'}</p>
      {/if}
      {#if result.snmp.rate}
        <p>Request rate: {result.snmp.rate.per_second} per second over {durationText(result.snmp.rate.window_ns)}.</p>
      {/if}
      {#if values.length > 0}
        <div class="adm-table-wrap">
          <table class="adm-table" data-testid="test-snmp-values">
            <thead><tr><th>Key</th><th>Index</th><th>Value</th></tr></thead>
            <tbody>
              {#each values as v, i (i)}
                <tr><td>{v.key}</td><td>{v.idx}</td><td class="wrap">{v.value}</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    {:else}
      <p class="adm-msg" data-kind="error" role="alert" data-testid="test-snmp-error">No SNMP result came back.</p>
    {/if}

    <details>
      <summary>Raw result</summary>
      <pre class="adm-raw" data-testid="test-raw">{JSON.stringify(result, null, 2)}</pre>
    </details>
  </div>
{/if}

<style>
  .result {
    margin-top: 1rem;
  }
  h3 {
    margin: 1rem 0 0.5rem;
    font-size: 0.95rem;
    font-weight: 600;
  }
</style>
