<script lang="ts">
  // One server, compact: the latest sample (θ ± u, δ, root distance, LI,
  // stratum, refid), status, Δ against the comparison base and a θ chart
  // with its ± u band for the last hour. For Meinberg devices with an SNMP
  // snapshot, a row of device status chips (text always with the colour)
  // and, collapsed by default, the full device block. Fields the API omits
  // (hidden identifiers or position) are not shown at all.
  import { onMount } from 'svelte';
  import type { CardData, Part, ServerInfo } from './api';
  import {
    alarmDescShown,
    familyLabel,
    latestDelta,
    latestSample,
    ptpAccuracyText,
    ptpSourceText,
    ptpTone,
    sortByT,
    syncTone,
  } from './card';
  import CardChart from './charts/CardChart.svelte';
  import { rateSeries, refclockSeries, thetaSeries } from './charts/card';
  import {
    formatCount,
    formatDurationS,
    formatExactNs,
    formatRange,
    formatSig,
    formatUncertain,
    liMeaning,
    nsToMs,
    relTime,
    utcString,
  } from './format';
  import { toneShape } from './status';
  import StatusBadge from './StatusBadge.svelte';

  // startOpen: the initial state of the device block (tests render it open; the page restores the remembered state on mount).
  let { server, data, now, startOpen = false }: { server: ServerInfo; data: CardData | null; now: number; startOpen?: boolean } = $props();

  const samples = $derived(data?.samples ? sortByT(data.samples) : []);
  const last = $derived(latestSample(samples));
  const lastMs = $derived(last ? nsToMs(last.t_ns) : 0);
  const delta = $derived(latestDelta(server, data?.comparison ?? null));
  const theta = $derived(thetaSeries(samples, server.interval_s));
  // The range is shown at the resolution of the largest u in the window.
  const thetaRange = $derived(
    samples.length > 0
      ? formatRange(
          Math.min(...samples.map((s) => s.offset_ns)),
          Math.max(...samples.map((s) => s.offset_ns)),
          Math.max(...samples.map((s) => s.uncertainty_ns)),
        )
      : '',
  );
  const failed = $derived(data?.failed ?? []);
  const PART_NAMES: Record<Part, string> = {
    samples: 'samples',
    status: 'status',
    comparison: 'Δ',
    snmp: 'device data',
    reqrate: 'request rate',
    refclock: 'refclock offset',
  };
  /** The chart window: the last hour of the device clock (the API's range). */
  const xMax = $derived(now / 1000);
  const xMin = $derived(xMax - 3600);

  const snmp = $derived(data?.snmp ?? null);
  const snap = $derived(snmp?.snapshot ?? null);
  const rates = $derived(data?.reqrate ? sortByT(data.reqrate.rates) : []);
  const lastRate = $derived(rates.length > 0 ? rates[rates.length - 1] : null);
  const rate = $derived(rateSeries(rates, data?.reqrate?.average_over_s ?? null));
  const offsets = $derived(data?.refclockOffset ? sortByT(data.refclockOffset) : []);
  const refOff = $derived(refclockSeries(offsets));
  const alarmCount = $derived(Array.isArray(snmp?.alarm_list) ? snmp.alarm_list.length : null);
  const identifiers = $derived(
    snap
      ? ([
          ['serial', snap.device.serial],
          ['firmware', snap.device.firmware],
          ['system description', snap.device.sys_descr],
          ['NTP version', snap.ntp.version],
        ].filter(([, v]) => v !== undefined && v !== '') as [string, string][])
      : [],
  );

  // The device block's open state, remembered per server for the session.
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
  const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
</script>

<article class="card" class:expanded={open} data-testid="card-{server.id}">
  <header>
    <div class="title">
      <a href="/server/{server.id}" data-testid="label">{server.label}</a>
      {#if server.is_reference}<span class="tag">reference</span>{/if}
    </div>
    <div class="status-row"><StatusBadge status={data?.status ?? null} /></div>
  </header>

  {#if failed.length > 0}
    <p class="warn-note" data-testid="card-refresh-note">
      Could not be refreshed: {failed.map((p) => PART_NAMES[p]).join(', ')}{failed.includes('samples') && data?.samples
        ? ' (showing the last data received)'
        : ''}.
    </p>
  {/if}
  {#if data === null}
    <p class="muted">Loading…</p>
  {:else if data.samples === null}
    <p class="muted" data-testid="samples-unavailable">Samples unavailable: the request failed.</p>
  {:else if last === null}
    <p class="muted" data-testid="no-sample">No sample in the last hour.</p>
  {:else}
    <div class="theta">
      <span class="sym" title="offset θ ± u, u = δ/2">θ</span>
      <span data-testid="theta">{formatUncertain(last.offset_ns, last.uncertainty_ns).text}</span>
    </div>
    <p class="delta">
      <span data-testid="delta" title={delta.title}>{delta.text}</span>
      {#if delta.mode}<span class="mode" data-testid="delta-mode">{delta.mode}</span>{/if}
    </p>
    <dl class="fields">
      <dt title="round-trip delay">δ</dt>
      <dd data-testid="delay">{formatSig(last.delay_ns)}</dd>
      <dt title="root delay / 2 + root dispersion, as the server reports them">root distance</dt>
      <dd data-testid="rootdist">{formatSig(last.root_delay_ns / 2 + last.root_disp_ns)}</dd>
      <dt>LI</dt>
      <dd data-testid="li">{last.li} ({liMeaning(last.li)})</dd>
      <dt>stratum</dt>
      <dd data-testid="stratum">{last.stratum}</dd>
      <dt>refid</dt>
      <dd data-testid="refid">{last.refid || '—'}{last.refid_meaning ? ` — ${last.refid_meaning}` : ''}</dd>
      <dt>last seen</dt>
      <dd data-testid="last-seen">{relTime(lastMs, now)} · <span class="nw">{utcString(lastMs)}</span></dd>
    </dl>
    <figure class="graph">
      <CardChart
        series={theta}
        {xMin}
        {xMax}
        testid="spark-theta"
        label="Offset θ ± u over the last hour, {thetaRange}"
      />
      <figcaption data-testid="theta-caption" title="line: θ per sample; shaded: θ ± u, u = δ/2">
        θ ± u, last hour (UTC): {thetaRange}
      </figcaption>
    </figure>
  {/if}

  {#if snmp && snap}
    <section class="snmp" data-testid="snmp">
      <ul class="chips" data-testid="device-status" aria-label="Device status (SNMP)">
        {#each snap.refclocks ?? [] as rc (rc.index)}
          {#if rc.state || rc.substate}
            <li class="chip tone-{syncTone(rc.state)}" data-testid="rc-state" title="refclock {rc.index}: state · substate">
              <span class="swatch" data-shape={toneShape(syncTone(rc.state))} aria-hidden="true"></span>
              {`${familyLabel(rc.active_family || rc.family)} ${rc.state ?? '—'}${rc.substate ? ` · ${rc.substate}` : ''}`}
            </li>
          {/if}
          {#if rc.sats_good !== undefined || rc.sats_in_view !== undefined}
            <li class="chip" data-testid="rc-sats" title="satellites: good / in view (refclock {rc.index})">
              <span class="k">sats</span>
              {rc.sats_good ?? '—'}/{rc.sats_in_view ?? '—'}
              {#if rc.sats_good !== undefined && rc.sats_in_view !== undefined && rc.sats_in_view > 0}
                <span class="meter" aria-hidden="true"
                  ><span style:width="{Math.min(100, (100 * rc.sats_good) / rc.sats_in_view)}%"></span></span
                >
              {/if}
            </li>
          {/if}
        {/each}
        {#if snap.ntp.state}
          <li class="chip tone-{syncTone(snap.ntp.state)}" data-testid="ntp-state" title="NTP state as the device reports it">
            <span class="swatch" data-shape={toneShape(syncTone(snap.ntp.state))} aria-hidden="true"></span>
            NTP {snap.ntp.state}
          </li>
        {/if}
        {#each snap.ptp ?? [] as p (p.index)}
          <li class="chip tone-{ptpTone(p.port_state)}" data-testid="ptp-state" title="PTP instance {p.index}: port state">
            <span class="swatch" data-shape={toneShape(ptpTone(p.port_state))} aria-hidden="true"></span>
            PTP{p.interface ? ` ${p.interface}` : ''} {p.running === 'yes' ? (p.port_state ?? '—') : 'not running'}
          </li>
        {/each}
        {#if snap.ntp.refclock_offset_ns !== undefined}
          <li class="chip" title="refclock offset as the device reports it">
            <span class="k">refclock</span> <span data-testid="refclock-offset">{formatExactNs(snap.ntp.refclock_offset_ns)}</span>
          </li>
        {/if}
        {#if snap.load_avg && snap.load_avg.length > 0}
          <li class="chip" title="load average over 1, 5 and 15 minutes, as the device reports it">
            <span class="k">load</span> <span data-testid="load-avg">{snap.load_avg.join(' ')}</span>
          </li>
        {/if}
        {#if snap.clients !== undefined}
          <li class="chip"><span class="k">clients</span> <span data-testid="clients">{snap.clients}</span></li>
        {/if}
        {#if lastRate}
          <li class="chip" title="NTP requests per second, over {formatDurationS(lastRate.window_s)}">
            <span data-testid="reqrate">{formatCount(lastRate.rate)} req/s</span>
          </li>
        {/if}
        {#if alarmCount !== null && alarmCount > 0}
          <li class="chip tone-warn" data-testid="alarm-count">
            <span class="swatch" data-shape={toneShape('warn')} aria-hidden="true"></span>
            {plural(alarmCount, 'alarm', 'alarms')}
          </li>
        {/if}
      </ul>

      <div class="device" data-testid="device-details">
        <button
          type="button"
          class="device-toggle"
          data-testid="device-toggle"
          aria-expanded={open}
          aria-controls="device-{server.id}"
          onclick={toggle}
        >
          <span class="caret" aria-hidden="true">{open ? '▾' : '▸'}</span>
          Device details (SNMP, {snmp.profile})
          <span class="muted" title={utcString(nsToMs(snmp.t_ns))}>· {relTime(nsToMs(snmp.t_ns), now)}</span>
        </button>
        {#if open}
        <div class="device-body" id="device-{server.id}">
          {#if snmp.untested}
            <p class="warn-note">This device profile has not been verified against hardware.</p>
          {/if}
          <div class="text">
          {#if (snap.refclocks ?? []).length > 0}
          <div class="col" data-testid="col-refclock">
          <h4 class="col-head">Refclock</h4>
          {#each snap.refclocks ?? [] as rc (rc.index)}
            <div class="refclock" data-testid="refclock-{rc.index}">
              <div class="rc-head">
                Refclock {rc.index}: {familyLabel(rc.family)}{rc.model ? ` · ${rc.model}` : ''}
                {#if rc.active_family && rc.active_family !== rc.family}
                  <span class="muted">(active: {familyLabel(rc.active_family)})</span>
                {/if}
              </div>
              <dl class="fields">
                {#if rc.usage}<dt>usage</dt><dd data-testid="rc-usage">{rc.usage}</dd>{/if}
                {#if rc.tdop !== undefined || rc.pdop !== undefined}
                  <dt>TDOP / PDOP</dt>
                  <dd data-testid="rc-dop">{rc.tdop ?? '—'} / {rc.pdop ?? '—'}</dd>
                {/if}
                {#if rc.pzf_correlation_pct !== undefined}
                  <dt>PZF correlation</dt><dd>{rc.pzf_correlation_pct} %</dd>
                {/if}
                {#if rc.field_strength_pct !== undefined}
                  <dt>field strength</dt><dd>{rc.field_strength_pct} %</dd>
                {/if}
                {#if rc.gps_utc_offset_s !== undefined}
                  <dt>GPS − UTC</dt><dd>{rc.gps_utc_offset_s} s</dd>
                {/if}
                {#if rc.leap_second_date}<dt>leap second</dt><dd>{rc.leap_second_date}</dd>{/if}
                {#if rc.leap_announced}<dt>leap announced</dt><dd>{rc.leap_announced}</dd>{/if}
                {#if rc.position}
                  <dt>position</dt>
                  <dd data-testid="rc-position">
                    {rc.position.latitude ?? ''}
                    {rc.position.longitude ?? ''}{rc.position.altitude_m !== undefined ? `, ${rc.position.altitude_m} m` : ''}
                  </dd>
                {/if}
              </dl>
            </div>
          {/each}
          </div>
          {/if}
          {#if (snap.ptp ?? []).length > 0}
          <div class="col" data-testid="col-ptp">
          <h4 class="col-head">PTP</h4>
          {#each snap.ptp ?? [] as p (p.index)}
            <div class="refclock" data-testid="ptp-{p.index}">
              <div class="rc-head">PTP {p.index}{p.interface ? ` · ${p.interface}` : ''}</div>
              <dl class="fields">
                <dt>running</dt><dd>{p.running}</dd>
                {#if p.port_state}<dt>port state</dt><dd data-testid="ptp-port-state">{p.port_state}</dd>{/if}
                {#if p.clock_class !== undefined}<dt>clock class</dt><dd data-testid="ptp-class">{p.clock_class}</dd>{/if}
                {#if p.clock_accuracy}
                  <dt>clock accuracy</dt><dd data-testid="ptp-accuracy">{ptpAccuracyText(p.clock_accuracy)}</dd>
                {/if}
                {#if p.utc_offset_s !== undefined}
                  <dt>TAI − UTC</dt>
                  <dd data-testid="ptp-utc">{p.utc_offset_s} s{p.utc_offset_valid === 'no' ? ' (not valid)' : ''}</dd>
                {/if}
                {#if p.time_traceable || p.frequency_traceable}
                  <dt>traceable</dt>
                  <dd data-testid="ptp-traceable">time {p.time_traceable ?? '—'} · frequency {p.frequency_traceable ?? '—'}</dd>
                {/if}
                {#if p.time_source}<dt>time source</dt><dd data-testid="ptp-source">{ptpSourceText(p.time_source)}</dd>{/if}
                {#if p.unicast_slaves !== undefined}<dt>unicast slaves</dt><dd data-testid="ptp-slaves">{p.unicast_slaves}</dd>{/if}
                {#if p.clock_identity}<dt>clock identity</dt><dd data-testid="ptp-clock-id">{p.clock_identity}</dd>{/if}
                {#if p.port_identity}<dt>port identity</dt><dd>{p.port_identity}</dd>{/if}
                {#if p.gm_clock_identity}<dt>grandmaster</dt><dd>{p.gm_clock_identity}</dd>{/if}
                {#if p.parent_port_identity}<dt>parent port</dt><dd>{p.parent_port_identity}</dd>{/if}
              </dl>
            </div>
          {/each}
          </div>
          {/if}
          <div class="col" data-testid="col-device">
          <h4 class="col-head">Device</h4>
          <dl class="fields">
            {#if snap.sysref?.master_ref}
              <dt>system reference</dt><dd data-testid="sysref-ref">{snap.sysref.master_ref}</dd>
            {/if}
            {#if snap.sysref?.accuracy !== undefined}
              <dt title="mbgOsSysrefGlbStateMasterRefAccuracy as the device reports it; the MIB says ns, but the device's own web interface shows a different figure, so no unit is claimed">reference accuracy (raw)</dt>
              <dd data-testid="sysref-accuracy">{snap.sysref.accuracy}</dd>
            {/if}
            {#if snap.sysref?.variance !== undefined}
              <dt title="mbgOsSysrefGlbStateMasterRefVariance: no unit given by the MIB">reference variance</dt>
              <dd data-testid="sysref-variance">{snap.sysref.variance}</dd>
            {/if}
            {#if snap.sysref?.sys_sync}
              <dt>system sync</dt><dd data-testid="sysref-sync">{snap.sysref.sys_sync}</dd>
            {/if}
            {#if snap.temp_c !== undefined}<dt>temperature</dt><dd data-testid="temp">{snap.temp_c} °C</dd>{/if}
            {#if snap.psu && snap.psu.length > 0}
              <dt>PSU</dt><dd data-testid="psu">{snap.psu.map((p) => `${p.index} ${p.status}`).join(', ')}</dd>
            {/if}
            {#if snap.links && snap.links.length > 0}
              <dt>link</dt><dd data-testid="links">{snap.links.map((l) => `${l.name || l.index} ${l.state}`).join(', ')}</dd>
            {/if}
            {#if snap.load_avg && snap.load_avg.length > 0}
              <dt title="1, 5 and 15 minutes">load average</dt><dd data-testid="load-detail">{snap.load_avg.join(' / ')}</dd>
            {/if}
            {#if snap.cpu_load_pct && snap.cpu_load_pct.length > 0}
              <dt title="per processor, over the last minute">CPU load</dt>
              <dd data-testid="cpu-load">{snap.cpu_load_pct.map((p) => `${p} %`).join(', ')}</dd>
            {/if}
            {#if snap.todays_clients !== undefined}<dt>clients today</dt><dd>{snap.todays_clients}</dd>{/if}
            {#if lastRate}
              <dt>requests</dt>
              <dd data-testid="reqrate-detail">
                {formatCount(lastRate.rate)} req/s <span class="nw">(over {formatDurationS(lastRate.window_s)})</span>
              </dd>
            {/if}
            {#each identifiers as [k, v] (k)}
              <dt>{k}</dt><dd data-testid="id-{k.replace(/ /g, '-')}">{v}</dd>
            {/each}
          </dl>
          </div>
          </div>
          {#if Array.isArray(snmp.alarm_list) || snap.alarms !== undefined}
          <div class="alarms-row">
            <h4 class="col-head">Pending alarms</h4>
            <div data-testid="alarms">
              {#if Array.isArray(snmp.alarm_list)}
                {#each snmp.alarm_list as al (al.id)}
                  <div class="alarm" data-testid="alarm" title={al.description}>
                    <span class="nw">{al.id} · {al.name}</span>{#if alarmDescShown(al.name, al.description)}
                      <span class="muted alarm-desc">{al.description}</span>{/if}
                  </div>
                {:else}
                  none
                {/each}
              {:else}
                {snap.alarms || '—'}
              {/if}
            </div>
          </div>
          {/if}
          <div class="graphs">
          {#if open && rates.length > 0}
            <figure class="graph">
              <CardChart
                series={rate}
                {xMin}
                {xMax}
                testid="spark-reqrate"
                label="NTP requests per second over the last hour"
              />
              <figcaption>
                req/s, last hour, UTC
              </figcaption>
            </figure>
          {/if}
          {#if open && offsets.length > 0}
            <figure class="graph">
              <CardChart
                series={refOff}
                {xMin}
                {xMax}
                testid="spark-refclock"
                label="Device-reported refclock offset over the last hour"
              />
              <figcaption>
                refclock offset (device-reported), last hour, UTC
              </figcaption>
            </figure>
          {/if}
          </div>
        </div>
        {/if}
      </div>
    </section>
  {:else if server.snmp && failed.includes('snmp')}
    <section class="snmp" data-testid="snmp-unavailable">
      <p class="muted">Device data (SNMP) unavailable: the request failed.</p>
    </section>
  {/if}
</article>

<style>
  .card {
    border: 1px solid var(--rule);
    background: var(--surface);
    padding: 1rem;
    min-width: 0;
  }
  header {
    border-bottom: 1px solid var(--rule);
    padding-bottom: 0.6rem;
    margin-bottom: 0.75rem;
  }
  .title {
    display: flex;
    align-items: baseline;
    gap: 0.6rem;
    flex-wrap: wrap;
  }
  .title a {
    color: var(--text);
    font-weight: 700;
    text-decoration: none;
  }
  .title a:hover {
    text-decoration: underline;
  }
  .tag {
    font-size: 0.8em;
    color: var(--text-muted);
    border: 1px solid var(--rule);
    padding: 0 0.3rem;
  }
  .status-row {
    margin-top: 0.35rem;
  }
  .theta {
    font-size: 1.35rem;
    display: flex;
    gap: 0.6rem;
    align-items: baseline;
    flex-wrap: wrap;
  }
  .sym {
    color: var(--text-muted);
  }
  .delta {
    margin: 0.2rem 0 0.75rem;
    display: flex;
    flex-direction: column;
  }
  .mode {
    color: var(--text-muted);
    font-size: 0.8em;
  }
  .fields {
    display: grid;
    grid-template-columns: auto 1fr;
    gap: 0.15rem 1rem;
    margin: 0;
  }
  .fields dt {
    color: var(--text-muted);
    white-space: nowrap;
  }
  .fields dd {
    margin: 0;
    text-align: left;
    /* Wrap at spaces; break inside a word only when it cannot fit at all. */
    overflow-wrap: break-word;
    min-width: 0;
  }
  .nw {
    white-space: nowrap;
  }
  .graph {
    margin: 0.75rem 0 0;
    border-top: 1px solid var(--rule);
    padding-top: 0.5rem;
  }
  figcaption {
    color: var(--text-muted);
    font-size: 0.8em;
  }
  .snmp {
    margin-top: 0.9rem;
    border-top: 1px solid var(--rule);
    padding-top: 0.6rem;
  }
  .refclock {
    margin-bottom: 0.6rem;
  }
  .rc-head {
    margin-bottom: 0.2rem;
  }
  .muted {
    color: var(--text-muted);
    font-weight: 400;
  }
  .chips {
    list-style: none;
    margin: 0 0 0.5rem;
    padding: 0;
    display: flex;
    flex-wrap: wrap;
    gap: 0.35rem;
    font-size: 0.85em;
    font-variant-numeric: tabular-nums;
  }
  .chip {
    display: inline-flex;
    align-items: center;
    gap: 0.35rem;
    border: 1px solid var(--rule);
    background: var(--surface-2);
    padding: 0.1rem 0.45rem;
    max-width: 100%;
    overflow-wrap: anywhere;
  }
  .chip .k {
    color: var(--text-muted);
  }
  .chip .swatch {
    width: 0.6rem;
    height: 0.6rem;
    border: 1px solid var(--rule);
    background: var(--text-muted);
    flex: none;
  }
  .chip.tone-ok .swatch {
    background: var(--ok);
  }
  .chip.tone-bad .swatch {
    background: var(--bad);
  }
  .chip.tone-warn .swatch {
    background: var(--warn);
  }
  .meter {
    display: inline-block;
    width: 2.5rem;
    height: 0.4rem;
    border: 1px solid var(--rule);
    background: var(--surface);
  }
  .meter > span {
    display: block;
    height: 100%;
    background: var(--ok);
  }
  .device-toggle {
    appearance: none;
    background: none;
    border: 0;
    color: inherit;
    font: inherit;
    text-align: left;
    cursor: pointer;
    font-weight: 700;
    font-size: 0.95rem;
    padding: 0.2rem 0;
  }
  .device-toggle .caret {
    display: inline-block;
    width: 1em;
  }
  .device-toggle .muted {
    font-size: 0.85em;
    margin-left: 0.2rem;
  }
  .device-toggle:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .device-body {
    margin-top: 0.5rem;
  }
  .col-head {
    margin: 0 0 0.3rem;
    font-size: 0.8rem;
    font-weight: 700;
    text-transform: uppercase;
    letter-spacing: 0.04em;
    color: var(--text-muted);
  }
  .text {
    display: grid;
    gap: 0.75rem 2.5rem;
  }
  .alarms-row {
    margin-top: 0.75rem;
  }
  .graphs {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(16rem, 1fr));
    gap: 0.75rem 1.5rem;
    align-items: start;
  }
  .graphs .graph {
    margin: 0.75rem 0 0;
    min-width: 0;
  }
  /* Two text columns only when the card itself is wide enough (the card can
     be narrow in a wide window, e.g. on the server page). */
  .expanded .text {
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 22rem), 1fr));
    max-width: 900px;
  }
  .alarm + .alarm {
    margin-top: 0.2rem;
  }
  .alarm-desc {
    display: block;
    font-size: 0.85em;
  }
  .warn-note {
    color: var(--warn);
    font-size: 0.85em;
    margin: 0 0 0.5rem;
  }
</style>
