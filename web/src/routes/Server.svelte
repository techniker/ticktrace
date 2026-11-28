<script lang="ts">
  // Server detail. Page head (name, status), then the Live readout and
  // the Status panel side by side, the Device panel (status grid, the
  // Refclock / PTP / System blocks, the receiver of the device API and its
  // signal environment)
  // across the full width, and the server's graphs. On phones one column:
  // Live, device status, Status, device details, graphs.
  import { onMount } from 'svelte';
  import type { Part } from '../lib/api';
  import { Cards } from '../lib/cards.svelte';
  import { latestSample, sortByT } from '../lib/card';
  import { deviceFacts } from '../lib/devicefacts';
  import { freshApi } from '../lib/deviceapi';
  import { nsToMs, relTime, utcString } from '../lib/format';
  import StatusBadge from '../lib/StatusBadge.svelte';
  import RefreshNote from '../lib/RefreshNote.svelte';
  import GraphSection from '../lib/charts/GraphSection.svelte';
  import ReceiverPanel from '../lib/ReceiverPanel.svelte';
  import SignalEnvPanel from '../lib/SignalEnvPanel.svelte';
  import LiveReadout from '../lib/server/LiveReadout.svelte';
  import StatusPanel from '../lib/server/StatusPanel.svelte';
  import DeviceStatus from '../lib/server/DeviceStatus.svelte';
  import DeviceDetails from '../lib/server/DeviceDetails.svelte';
  import EmptyState from '../lib/ui/EmptyState.svelte';

  let { id }: { id: string } = $props();

  const num = $derived(/^\d+$/.test(id) ? Number(id) : NaN);
  const cards = new Cards();
  onMount(() => (Number.isFinite(num) ? cards.start(num) : undefined));

  const server = $derived(cards.servers?.find((s) => s.id === num) ?? null);
  const data = $derived(cards.data[num] ?? null);
  const status = $derived(data?.status ?? null);
  const last = $derived(data?.samples ? latestSample(sortByT(data.samples)) : null);
  const failed = $derived(data?.failed ?? []);
  const PART_NAMES: Record<Part, string> = {
    samples: 'samples',
    status: 'status',
    comparison: 'Δ',
    snmp: 'device data',
    reqrate: 'request rate',
    refclock: 'refclock offset',
    device_api: 'device API data',
  };

  const snmp = $derived(data?.snmp ?? null);
  const snap = $derived(snmp?.snapshot ?? null);
  const api = $derived(freshApi(data?.deviceApi));
  const facts = $derived(deviceFacts(data));
  const hasDevice = $derived(!!snap || !!api);
  const deviceFailed = $derived(
    !hasDevice && !!server && ((server.snmp && failed.includes('snmp')) || (!!server.device_api && failed.includes('device_api'))),
  );
  const deviceMeta = $derived(
    [snap && snmp ? `SNMP · ${snmp.profile}` : '', api ? 'Device API' : ''].filter(Boolean).join(' + ') +
      (snmp && snap ? ` · polled ${relTime(nsToMs(snmp.t_ns), cards.now)}` : api ? ` · polled ${relTime(nsToMs(api.t_ns), cards.now)}` : ''),
  );
  const deviceTitle = $derived(snmp && snap ? utcString(nsToMs(snmp.t_ns)) : api ? utcString(nsToMs(api.t_ns)) : '');
  const hasDetails = $derived(
    !!snap || !!api?.snapshot?.system || !!api?.snapshot?.identifiers || !!api?.snapshot?.receiver || !!api?.snapshot?.antenna || !!api?.snapshot?.skyplot,
  );
</script>

{#if !Number.isFinite(num) || (cards.servers !== null && server === null)}
  <EmptyState title="Server not found" href="/" linkText="Back to the dashboard" testid="server-not-found">
    No public server with id {id}.
  </EmptyState>
{:else if cards.error && !cards.servers}
  <RefreshNote error={cards.error} okAt={cards.okAt} />
{:else if server === null}
  <div class="page-head" aria-busy="true">
    <div><span class="skeleton w-60 head-skel"></span><span class="skeleton w-40"></span></div>
    <span class="sr-only">Loading…</span>
  </div>
{:else}
  <header class="page-head" data-testid="page-head">
    <div>
      <div class="title-row">
        <h1>{server.label}</h1>
        {#if server.is_reference}<span class="chip">reference</span>{/if}
      </div>
      {#if last}
        <p class="meta">
          stratum {last.stratum} · {last.refid || '—'} · last sample
          <span title={utcString(nsToMs(last.t_ns))}>{relTime(nsToMs(last.t_ns), cards.now)}</span>
        </p>
      {/if}
    </div>
    <div class="badge"><StatusBadge {status} /></div>
  </header>
  <RefreshNote error={cards.error} okAt={cards.okAt} />
  {#if failed.length > 0}
    <p class="note" data-kind="warn" data-testid="card-refresh-note">
      Could not be refreshed: {failed.map((p) => PART_NAMES[p]).join(', ')}{failed.includes('samples') && data?.samples
        ? ' (showing the last data received)'
        : ''}.
    </p>
  {/if}

  <div class="srv" class:has-device={hasDevice || deviceFailed} class:has-details={hasDetails} data-testid="server-layout">
    <section class="panel live" aria-labelledby="live-h" data-testid="live-panel">
      <div class="panel-head"><div class="title"><h2 id="live-h">Live</h2><span class="meta">latest sample</span></div></div>
      <LiveReadout {server} {data} now={cards.now} variant="page" />
    </section>

    <StatusPanel {status} now={cards.now} />

    {#if hasDevice}
      <section class="panel dev-top" data-testid="device-panel" aria-labelledby="device-h">
        <div class="panel-head">
          <div class="title"><h2 id="device-h">Device</h2><span class="meta" title={deviceTitle}>{deviceMeta}</span></div>
        </div>
        {#if facts.states.length + facts.metrics.length > 0}
          <DeviceStatus facts={[...facts.states, ...facts.metrics]} />
        {:else}
          <p class="muted">No device status reported.</p>
        {/if}
      </section>
      {#if hasDetails}
        <section class="panel dev-bottom" data-testid="device-details" aria-label="Device details">
          <h2 class="details-title">Device details</h2>
          <DeviceDetails {data} />
          {#if api}
            <div class="receiver-row">
              <ReceiverPanel deviceApi={data?.deviceApi} temp={data?.apiTemp} sats={data?.apiSats} cn0={data?.apiCn0} now={cards.now} />
            </div>
            {#key server.id}<SignalEnvPanel serverId={server.id} now={cards.now} />{/key}
          {/if}
        </section>
      {/if}
    {:else if deviceFailed}
      <section class="panel dev-top" data-testid="snmp-unavailable">
        <div class="panel-head"><div class="title"><h2>Device</h2></div></div>
        <p class="muted">Device data unavailable: the request failed.</p>
      </section>
    {/if}
  </div>

  <GraphSection servers={cards.servers ?? []} serverId={server.id} />
{/if}

<style>
  .title-row {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-2) var(--sp-3);
  }
  .badge {
    padding-top: 0.2rem;
  }
  .head-skel {
    height: 1.6rem;
  }
  .srv {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    grid-template-areas: 'live' 'status';
    gap: var(--sp-4);
    align-items: stretch;
  }
  .srv.has-device {
    grid-template-areas: 'live' 'devtop' 'status';
  }
  .srv.has-device.has-details {
    grid-template-areas: 'live' 'devtop' 'status' 'devbottom';
  }
  .live {
    grid-area: live;
  }
  .srv > :global(.status) {
    grid-area: status;
  }
  .dev-top {
    grid-area: devtop;
  }
  .dev-bottom {
    grid-area: devbottom;
  }
  .details-title {
    margin: 0 0 var(--sp-3);
    font-size: var(--fs-lg);
    font-weight: 600;
  }
  .receiver-row {
    margin-top: var(--sp-5);
  }
  @media (min-width: 720px) {
    .srv {
      grid-template-columns: repeat(2, minmax(0, 1fr));
      grid-template-areas: 'live status';
    }
    .srv.has-device {
      grid-template-areas: 'live status' 'devtop devtop';
    }
    .srv.has-device.has-details {
      grid-template-areas: 'live status' 'devtop devtop' 'devbottom devbottom';
    }
    /* Status grid and details read as one Device panel. */
    .srv.has-details .dev-top {
      border-bottom: 0;
      border-bottom-left-radius: 0;
      border-bottom-right-radius: 0;
      padding-bottom: var(--sp-2);
    }
    .dev-bottom {
      margin-top: calc(-1 * var(--sp-4));
      border-top: 0;
      border-top-left-radius: 0;
      border-top-right-radius: 0;
    }
    .details-title {
      position: absolute;
      width: 1px;
      height: 1px;
      overflow: hidden;
      clip-path: inset(50%);
      white-space: nowrap;
    }
  }
  @media (min-width: 1100px) {
    .srv {
      grid-template-columns: minmax(0, 5fr) minmax(0, 7fr);
    }
  }
</style>
