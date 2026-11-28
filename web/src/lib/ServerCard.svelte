<script lang="ts">
  // One server on the dashboard, as a summary: name and status, θ ± u, Δ
  // against the comparison base, the protocol fields and the θ chart of
  // the last hour. With device data (SNMP snapshot or a fresh meinbergOS
  // API snapshot) a row of state chips and at most three metric chips, and
  // a device section, collapsed by default and remembered per server for
  // the session, with the key device facts. The server page has the full
  // view; "Full details" leads there. Fields the API omits (private
  // groups, hidden identifiers or position) are not shown at all.
  import { onMount } from 'svelte';
  import type { CardData, Part, ServerInfo } from './api';
  import { familyLabel, latestSample, ptpAccuracyText, sortByT } from './card';
  import { CARD_METRIC_CHIPS, deviceFacts } from './devicefacts';
  import { freshApi, satSystems, systemName } from './deviceapi';
  import { nsToMs, relTime, utcString } from './format';
  import LiveReadout from './server/LiveReadout.svelte';
  import { toneShape, type Tone } from './status';
  import StatusBadge from './StatusBadge.svelte';
  import Chip from './ui/Chip.svelte';

  // startOpen: the initial state of the device section (tests render it open; the page restores the remembered state on mount).
  let { server, data, now, startOpen = false }: { server: ServerInfo; data: CardData | null; now: number; startOpen?: boolean } = $props();

  const last = $derived(data?.samples ? latestSample(sortByT(data.samples)) : null);
  const lastMs = $derived(last ? nsToMs(last.t_ns) : 0);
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
  const asnap = $derived(api?.snapshot ?? null);
  const facts = $derived(deviceFacts(data));
  const chipMetrics = $derived(facts.metrics.slice(0, CARD_METRIC_CHIPS));
  const moreMetrics = $derived(facts.metrics.slice(CARD_METRIC_CHIPS));
  const systems = $derived(satSystems(asnap));
  const sourceLabel = $derived([snap ? `SNMP, ${snmp?.profile}` : '', asnap ? 'API' : ''].filter(Boolean).join(' · '));
  const deviceAt = $derived(
    snmp && api ? (BigInt(snmp.t_ns) > BigInt(api.t_ns) ? snmp.t_ns : api.t_ns) : (snmp?.t_ns ?? api?.t_ns ?? null),
  );
  const alarmList = $derived(Array.isArray(snmp?.alarm_list) ? snmp.alarm_list : null);

  // The device section's open state, remembered per server for the session.
  const openKey = $derived(`ticktrace.card-open.${server.id}`);
  // svelte-ignore state_referenced_locally
  let open = $state(startOpen);
  onMount(() => {
    try {
      open = sessionStorage.getItem(openKey) === '1';
    } catch {
      /* storage unavailable: start collapsed */
    }
  });
  function toggle() {
    open = !open;
    try {
      sessionStorage.setItem(openKey, open ? '1' : '0');
    } catch {
      /* not remembered */
    }
  }
  const psuTone = (s: string): Tone => (/ok|up/i.test(s) ? 'ok' : /down|fail|error/i.test(s) ? 'bad' : 'none');
  const linkTone = (s: string): Tone => (/^up$/i.test(s) ? 'ok' : 'none');
</script>

<article class="panel card" class:expanded={open} data-testid="card-{server.id}">
  <header>
    <div class="title">
      <a href="/server/{server.id}" data-testid="label">{server.label}</a>
      {#if server.is_reference}<span class="chip">reference</span>{/if}
      {#if last}
        <span class="seen" title="last sample: {utcString(lastMs)}"
          >last sample <span data-testid="last-seen">{relTime(lastMs, now)}</span></span
        >
      {/if}
    </div>
    <div class="status-row">
      <StatusBadge status={data?.status ?? null} />
    </div>
  </header>

  {#if failed.length > 0}
    <p class="note" data-kind="warn" data-testid="card-refresh-note">
      Could not be refreshed: {failed.map((p) => PART_NAMES[p]).join(', ')}{failed.includes('samples') && data?.samples
        ? ' (showing the last data received)'
        : ''}.
    </p>
  {/if}

  <div class="card-body">
  <div class="summary">
    <LiveReadout {server} {data} {now} variant="card" />
  </div>

  {#if (snmp && snap) || asnap}
    <section class="snmp" data-testid="snmp">
      <ul class="chips" data-testid="device-status" aria-label="Device status">
        {#if api?.signal_alert}
          <Chip tag="li" tone="warn" title="{api.signal_alert.title}: a deviation from this site's normal C/N0, see the server page" testid="api-signal-alert"
            >{api.signal_alert.text}</Chip
          >
        {/if}
        {#each facts.states as f (f.key)}
          <Chip tag="li" tone={f.tone ?? 'none'} title={f.title} testid={f.testid}>{f.chipText}</Chip>
        {/each}
        {#each chipMetrics as f (f.key)}
          <Chip tag="li" label={f.chipKey} title={f.title} testid={f.testid}
            >{#if f.valueTestid}<span data-testid={f.valueTestid}>{f.chipText}</span>{:else}{f.chipText}{/if}{#if f.meter !== undefined}<span
                class="meter"
                aria-hidden="true"><span style:width="{f.meter}%"></span></span
              >{/if}</Chip
          >
        {/each}
        {#if moreMetrics.length > 0}
          <li><a class="chip more" href="/server/{server.id}" title="All device facts on the server page">+{moreMetrics.length}</a></li>
        {/if}
      </ul>

      <div class="device" data-testid="device-compact">
        <button
          type="button"
          class="device-toggle"
          data-testid="device-toggle"
          aria-expanded={open}
          aria-controls="device-{server.id}"
          onclick={toggle}
        >
          <span class="caret" aria-hidden="true">{open ? '▾' : '▸'}</span>
          <span>Device details ({sourceLabel})</span>
          {#if deviceAt}<span class="muted when" title={utcString(nsToMs(deviceAt))}>{relTime(nsToMs(deviceAt), now)}</span>{/if}
        </button>
        {#if open}
          <div class="device-body" id="device-{server.id}">
            {#if snmp?.untested}
              <p class="note" data-kind="warn">This device profile has not been verified against hardware.</p>
            {/if}
            <dl class="kv facts">
              {#each moreMetrics as f (f.key)}
                <dt>{f.label}</dt>
                <dd data-testid={f.testid}><span data-testid={f.valueTestid}>{f.value}</span></dd>
              {/each}
              {#each snap?.refclocks ?? [] as rc (rc.index)}
                <dt>{(snap?.refclocks ?? []).length > 1 ? `refclock ${rc.index}` : 'refclock'}</dt>
                <dd data-testid="refclock-{rc.index}">
                  {familyLabel(rc.family)}{rc.model ? ` · ${rc.model}` : ''}{#if rc.usage}<span class="muted">
                      · <span data-testid="rc-usage">{rc.usage}</span></span
                    >{/if}
                </dd>
                {#if rc.tdop !== undefined || rc.pdop !== undefined}
                  <dt>TDOP / PDOP</dt>
                  <dd data-testid="rc-dop">{rc.tdop ?? '—'} / {rc.pdop ?? '—'}</dd>
                {/if}
                {#if rc.pzf_correlation_pct !== undefined}
                  <dt>PZF correlation</dt><dd>{rc.pzf_correlation_pct} %</dd>
                {/if}
              {/each}
              {#each snap?.ptp ?? [] as p (p.index)}
                {#if p.running === 'yes' && (p.clock_class !== undefined || p.clock_accuracy)}
                  <dt>PTP{p.interface ? ` ${p.interface}` : ` ${p.index}`}</dt>
                  <dd>
                    {p.clock_class !== undefined ? `class ${p.clock_class}` : ''}{p.clock_class !== undefined && p.clock_accuracy ? ' · ' : ''}{p.clock_accuracy
                      ? ptpAccuracyText(p.clock_accuracy)
                      : ''}
                  </dd>
                {/if}
              {/each}
              {#if snap?.sysref?.master_ref}
                <dt>system reference</dt>
                <dd data-testid="sysref-ref">{snap.sysref.master_ref}</dd>
              {/if}
              {#if snap?.sysref?.sys_sync}
                <dt>system sync</dt><dd data-testid="sysref-sync">{snap.sysref.sys_sync}</dd>
              {/if}
              {#if snap?.temp_c !== undefined}<dt>temperature</dt><dd data-testid="temp">{snap.temp_c} °C</dd>{/if}
              {#if snap?.psu && snap.psu.length > 0}
                <dt>PSU</dt>
                <dd class="minis" data-testid="psu">
                  {#each snap.psu as p, i (p.index)}<span class="chip tone-{psuTone(p.status)}"
                      ><span class="swatch" data-shape={toneShape(psuTone(p.status))} aria-hidden="true"></span>{p.index} {p.status}</span
                    >{#if i < snap.psu.length - 1}<span class="sr-only">{', '}</span>{/if}{/each}
                </dd>
              {/if}
              {#if snap?.links && snap.links.length > 0}
                <dt>link</dt>
                <dd class="minis" data-testid="links">
                  {#each snap.links as l, i (l.index)}<span class="chip tone-{linkTone(l.state)}"
                      ><span class="swatch" data-shape={toneShape(linkTone(l.state))} aria-hidden="true"></span>{l.name || l.index}
                      {l.state}</span
                    >{#if i < snap.links.length - 1}<span class="sr-only">{', '}</span>{/if}{/each}
                </dd>
              {/if}
              {#if asnap?.receiver?.operation_mode}
                <dt>operation</dt><dd data-testid="api-opmode">{asnap.receiver.operation_mode}</dd>
              {/if}
              {#if systems.length > 0}
                <dt>constellations</dt>
                <dd class="minis">
                  {#each systems as sy, i (sy.type)}<span class="chip" data-testid="api-sys-{sy.type.toLowerCase()}"
                      ><span class="k">{systemName(sy.type)}</span> {sy.used}/{sy.in_view}</span
                    >{#if i < systems.length - 1}<span class="sr-only">{', '}</span>{/if}{/each}
                </dd>
              {/if}
              {#if asnap?.system?.model}<dt>model</dt><dd data-testid="api-sys-model">{asnap.system.model}</dd>{/if}
              {#if snmp && snap && (alarmList || snap.alarms !== undefined)}
                <dt>pending alarms</dt>
                <dd data-testid="alarms">
                  {#if alarmList}
                    {#each alarmList as al (al.id)}
                      <span class="alarm" data-testid="alarm" title={al.description}>{al.id} · {al.name}</span>
                    {:else}
                      none
                    {/each}
                  {:else}
                    {snap.alarms || '—'}
                  {/if}
                </dd>
              {/if}
            </dl>
          </div>
        {/if}
      </div>
    </section>
  {:else if (server.snmp && failed.includes('snmp')) || (server.device_api && failed.includes('device_api'))}
    <section class="snmp" data-testid="snmp-unavailable">
      <p class="muted">Device data unavailable: the request failed.</p>
    </section>
  {/if}
  </div>

  <footer>
    <a class="details-link" href="/server/{server.id}" data-testid="card-details">Full details <span aria-hidden="true">→</span></a>
  </footer>
</article>

<style>
  .card {
    gap: 0;
  }
  header {
    display: flex;
    flex-direction: column;
    gap: var(--sp-1);
    padding-bottom: var(--sp-3);
    margin-bottom: var(--sp-3);
    border-bottom: 1px solid var(--rule);
  }
  .title {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-2);
    min-width: 0;
  }
  .title a {
    color: var(--text);
    font-size: var(--fs-lg);
    font-weight: 600;
    text-decoration: none;
    overflow-wrap: anywhere;
  }
  .title a:hover {
    text-decoration: underline;
  }
  .seen {
    margin-left: auto;
    color: var(--text-muted);
    font-size: var(--fs-xs);
    white-space: nowrap;
  }
  .card-body {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-width: 0;
  }
  /* The summary keeps its natural height so the chart follows the protocol
     fields in every card; spare row height collects below the device
     section, above "Full details". */
  .summary {
    display: flex;
    flex-direction: column;
    min-width: 0;
  }
  .snmp {
    margin-top: var(--sp-3);
    padding-top: var(--sp-3);
    border-top: 1px solid var(--rule);
    min-width: 0;
  }
  /* Open on a wide screen: the card takes the whole row, the summary on the
     left and the device section on the right. */
  @media (min-width: 720px) {
    .expanded .card-body {
      display: grid;
      grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
      gap: 0 var(--sp-5);
      align-items: start;
    }
    .expanded .snmp {
      margin-top: 0;
      padding: 0 0 0 var(--sp-5);
      border-top: 0;
      border-left: 1px solid var(--rule);
    }
  }
  @media (min-width: 1100px) {
    .expanded .card-body {
      grid-template-columns: minmax(0, 2fr) minmax(0, 3fr);
    }
    .expanded .facts {
      grid-template-columns: minmax(7rem, max-content) minmax(0, 1fr) minmax(7rem, max-content) minmax(0, 1fr);
    }
  }
  .device {
    margin-top: var(--sp-2);
  }
  .device-toggle {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0 var(--sp-2);
    width: 100%;
    min-height: 2.25rem;
    padding: 0;
    border: 0;
    background: none;
    color: var(--text);
    font: inherit;
    font-size: var(--fs-sm);
    font-weight: 600;
    text-align: left;
    cursor: pointer;
  }
  .device-toggle:hover {
    color: var(--accent);
  }
  .caret {
    display: inline-block;
    width: 1em;
  }
  .when {
    font-weight: 400;
  }
  .device-body {
    margin-top: var(--sp-2);
    padding: var(--sp-3);
    border-radius: var(--radius-sm);
    background: var(--surface-2);
  }
  .facts {
    font-size: var(--fs-sm);
  }
  .minis {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  .minis .chip {
    background: var(--surface);
    font-size: var(--fs-xs);
  }
  .alarm {
    display: block;
  }
  footer {
    margin-top: var(--sp-3);
    padding-top: var(--sp-2);
    border-top: 1px solid var(--rule);
  }
  .details-link {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-1);
    min-height: 2rem;
    font-size: var(--fs-sm);
    text-decoration: none;
  }
  .details-link:hover {
    text-decoration: underline;
  }
  @media (max-width: 719.98px) {
    /* A 44 px hit area for the card title without changing the layout. */
    .title a {
      padding-block: 0.6rem;
      margin-block: -0.6rem;
    }
    .device-toggle,
    .details-link {
      min-height: var(--tap);
    }
  }
</style>
