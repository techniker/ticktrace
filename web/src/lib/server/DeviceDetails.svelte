<script lang="ts">
  // The server page's device details below the status grid: Refclock, PTP
  // (one block per port) and System side by side from 1100 px, then the
  // pending alarms. Each block is a <details>: always open on wider
  // screens; on phones Refclock starts open, PTP only with one port, and
  // System closed. Fields the snapshot lacks (private groups, hidden
  // identifiers or position) are not shown at all.
  import { onMount } from 'svelte';
  import type { CardData } from '../api';
  import { alarmDescShown, familyLabel, ptpAccuracyText, ptpSourceText, sortByT } from '../card';
  import { freshApi, num, uptimeText } from '../deviceapi';
  import { formatCount, formatDurationS } from '../format';
  import { toneShape, type Tone } from '../status';

  let { data }: { data: CardData | null } = $props();

  const snmp = $derived(data?.snmp ?? null);
  const snap = $derived(snmp?.snapshot ?? null);
  const api = $derived(freshApi(data?.deviceApi));
  const asys = $derived(api?.snapshot?.system ?? null);
  const aids = $derived(api?.snapshot?.identifiers ?? null);
  const rates = $derived(data?.reqrate ? sortByT(data.reqrate.rates) : []);
  const lastRate = $derived(rates.length > 0 ? rates[rates.length - 1] : null);
  const refclocks = $derived(snap?.refclocks ?? []);
  const ptp = $derived(snap?.ptp ?? []);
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
  const hasSystem = $derived(
    !!snap?.sysref ||
      snap?.temp_c !== undefined ||
      (snap?.psu?.length ?? 0) > 0 ||
      (snap?.links?.length ?? 0) > 0 ||
      (snap?.cpu_load_pct?.length ?? 0) > 0 ||
      snap?.todays_clients !== undefined ||
      !!lastRate ||
      identifiers.length > 0 ||
      !!asys ||
      !!aids,
  );
  const hasAlarms = $derived(!!snmp && !!snap && (Array.isArray(snmp.alarm_list) || snap.alarms !== undefined));
  const cols = $derived([refclocks.length > 0 ? 1 : 0, ptp.length > 1 ? 2 : ptp.length, hasSystem ? 1 : 0].reduce((a, b) => a + b, 0));

  // Open state of the blocks: all open on wider screens.
  let wide = $state(true);
  let openRc = $state(true);
  let openPtp = $state(true);
  let openSys = $state(true);
  onMount(() => {
    const mq = matchMedia('(min-width: 720px)');
    const apply = () => {
      wide = mq.matches;
      openRc = true;
      openPtp = wide || ptp.length < 2;
      openSys = wide;
    };
    apply();
    mq.addEventListener('change', apply);
    return () => mq.removeEventListener('change', apply);
  });

  const psuTone = (s: string): Tone => (/ok|up/i.test(s) ? 'ok' : /down|fail|error/i.test(s) ? 'bad' : 'none');
  const linkTone = (s: string): Tone => (/^up$/i.test(s) ? 'ok' : 'none');
</script>

{#if snmp?.untested}
  <p class="note" data-kind="warn">This device profile has not been verified against hardware.</p>
{/if}

{#if cols > 0}
  <div class="blocks" class:wide style:--cols={cols}>
    {#if refclocks.length > 0}
      <details class="block" bind:open={openRc} data-testid="col-refclock">
        <summary class="group-label">Refclock</summary>
        {#each refclocks as rc (rc.index)}
          <div class="item" data-testid="refclock-{rc.index}">
            <p class="item-head">
              Refclock {rc.index} · {familyLabel(rc.family)}{rc.model ? ` · ${rc.model}` : ''}
              {#if rc.active_family && rc.active_family !== rc.family}
                <span class="muted">(active: {familyLabel(rc.active_family)})</span>
              {/if}
            </p>
            <dl class="kv">
              {#if rc.state}<dt>state</dt><dd>{rc.state}{rc.substate ? ` · ${rc.substate}` : ''}</dd>{/if}
              {#if rc.usage}<dt>usage</dt><dd data-testid="rc-usage">{rc.usage}</dd>{/if}
              {#if rc.sats_good !== undefined || rc.sats_in_view !== undefined}
                <dt>satellites</dt><dd>{rc.sats_good ?? '—'} good / {rc.sats_in_view ?? '—'} in view</dd>
              {/if}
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
      </details>
    {/if}

    {#if ptp.length > 0}
      <details class="block" class:span-2={ptp.length > 1} bind:open={openPtp} data-testid="col-ptp">
        <summary class="group-label">PTP</summary>
        <div class="ports">
          {#each ptp as p (p.index)}
            <div class="item" data-testid="ptp-{p.index}">
              <p class="item-head">PTP {p.index}{p.interface ? ` · ${p.interface}` : ''}</p>
              <dl class="kv">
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
                {#if p.clock_identity}<dt>clock identity</dt><dd class="id" data-testid="ptp-clock-id">{p.clock_identity}</dd>{/if}
                {#if p.port_identity}<dt>port identity</dt><dd class="id">{p.port_identity}</dd>{/if}
                {#if p.gm_clock_identity}<dt>grandmaster</dt><dd class="id">{p.gm_clock_identity}</dd>{/if}
                {#if p.parent_port_identity}<dt>parent port</dt><dd class="id">{p.parent_port_identity}</dd>{/if}
              </dl>
            </div>
          {/each}
        </div>
      </details>
    {/if}

    {#if hasSystem}
      <details class="block" bind:open={openSys} data-testid="col-device">
        <summary class="group-label">System</summary>
        <dl class="kv" class:cols-2={cols === 1}>
          {#if snap?.sysref?.master_ref}
            <dt>system reference</dt><dd data-testid="sysref-ref">{snap.sysref.master_ref}</dd>
          {/if}
          {#if snap?.sysref?.accuracy !== undefined}
            <dt
              title="mbgOsSysrefGlbStateMasterRefAccuracy as the device reports it; the MIB says ns, but the device's own web interface shows a different figure, so no unit is claimed"
            >
              reference accuracy
            </dt>
            <dd><span data-testid="sysref-accuracy">{snap.sysref.accuracy}</span> <span class="raw" title="raw device value, no unit claimed">raw</span></dd>
          {/if}
          {#if snap?.sysref?.variance !== undefined}
            <dt title="mbgOsSysrefGlbStateMasterRefVariance: no unit given by the MIB">reference variance</dt>
            <dd><span data-testid="sysref-variance">{snap.sysref.variance}</span> <span class="raw" title="raw device value, no unit given by the MIB">raw</span></dd>
          {/if}
          {#if snap?.sysref?.sys_sync}
            <dt>system sync</dt><dd data-testid="sysref-sync">{snap.sysref.sys_sync}</dd>
          {/if}
          {#if snap?.temp_c !== undefined}<dt>temperature</dt><dd data-testid="temp">{snap.temp_c} °C</dd>{/if}
          {#if snap?.psu && snap.psu.length > 0}
            <dt>PSU</dt>
            <dd class="minis" data-testid="psu">
              {#each snap.psu as p, i (p.index)}<span class="chip tone-{psuTone(p.status)}"
                  ><span class="swatch" data-shape={toneShape(psuTone(p.status))} aria-hidden="true"
                  ></span>{p.index} {p.status}</span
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
          {#if snap?.cpu_load_pct && snap.cpu_load_pct.length > 0}
            <dt title="per processor, over the last minute">CPU load</dt>
            <dd data-testid="cpu-load">{snap.cpu_load_pct.map((p) => `${p} %`).join(', ')}</dd>
          {/if}
          {#if snap?.todays_clients !== undefined}<dt>clients today</dt><dd>{snap.todays_clients}</dd>{/if}
          {#if lastRate}
            <dt>requests</dt>
            <dd data-testid="reqrate-detail">
              {formatCount(lastRate.rate)} req/s <span class="nw muted">(over {formatDurationS(lastRate.window_s)})</span>
            </dd>
          {/if}
          {#each identifiers as [k, v] (k)}
            <dt>{k}</dt><dd data-testid="id-{k.replace(/ /g, '-')}">{v}</dd>
          {/each}
          {#if asys?.model}<dt>model</dt><dd data-testid="api-sys-model">{asys.model}</dd>{/if}
          {#if asys?.cpu_pct !== undefined}<dt>CPU</dt><dd data-testid="api-cpu-detail">{num(asys.cpu_pct)} %</dd>{/if}
          {#if asys?.ram_pct !== undefined}
            <dt>RAM used</dt><dd>{num(asys.ram_pct)} %{asys.ram_size_mb ? ` of ${num(asys.ram_size_mb, 0)} MB` : ''}</dd>
          {/if}
          {#if asys?.load && asys.load.length > 0 && !(snap?.load_avg && snap.load_avg.length > 0)}
            <dt title="1, 5 and 15 minutes">load average</dt><dd data-testid="load-detail">{asys.load.join(' / ')}</dd>
          {/if}
          {#if asys?.uptime_s !== undefined}<dt>uptime</dt><dd>{uptimeText(asys.uptime_s)}</dd>{/if}
          {#if asys?.power_supplies && asys.power_supplies.length > 0 && !(snap?.psu && snap.psu.length > 0)}
            <dt>PSU</dt>
            <dd class="minis" data-testid="api-psu-detail">
              {#each asys.power_supplies as p, i (p.index)}<span class="chip tone-{psuTone(p.state)}"
                  ><span class="swatch" data-shape={toneShape(psuTone(p.state))} aria-hidden="true"
                  ></span>{p.index + 1} {p.state}</span
                >{#if i < asys.power_supplies.length - 1}<span class="sr-only">{', '}</span>{/if}{/each}
            </dd>
          {/if}
          {#if aids?.receiver_firmware}
            <dt>receiver firmware</dt><dd data-testid="api-firmware">{aids.receiver_firmware}{aids.receiver_fpga ? ` (FPGA ${aids.receiver_fpga})` : ''}</dd>
          {/if}
          {#if aids?.system_serial}<dt>serial</dt><dd data-testid="api-serial">{aids.system_serial}</dd>{/if}
          {#if aids?.receiver_serial}<dt>receiver serial</dt><dd>{aids.receiver_serial}</dd>{/if}
        </dl>
      </details>
    {/if}
  </div>
{/if}

{#if hasAlarms && snmp && snap}
  <div class="alarms-row">
    <p class="group-label">Pending alarms</p>
    <div data-testid="alarms">
      {#if Array.isArray(snmp.alarm_list)}
        {#each snmp.alarm_list as al (al.id)}
          <div class="alarm" data-testid="alarm" title={al.description}>
            <span class="swatch tone-warn" data-shape="triangle" aria-hidden="true"></span>
            <span><span class="nw">{al.id} · {al.name}</span>{#if alarmDescShown(al.name, al.description)}
                <span class="muted alarm-desc">{al.description}</span>{/if}</span>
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

<style>
  .blocks {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--sp-4) var(--sp-5);
  }
  @media (min-width: 1100px) {
    .blocks {
      grid-template-columns: repeat(var(--cols, 3), minmax(0, 1fr));
    }
    .span-2 {
      grid-column: span 2;
    }
  }
  .block {
    min-width: 0;
  }
  .block > summary {
    display: flex;
    align-items: center;
    list-style: none;
    padding-bottom: var(--sp-1);
    border-bottom: 1px solid var(--rule);
    margin-bottom: var(--sp-3);
  }
  .block > summary::-webkit-details-marker {
    display: none;
  }
  /* On wider screens the blocks are always open: the summary is a label. */
  .wide .block > summary {
    pointer-events: none;
  }
  @media (max-width: 719.98px) {
    .block > summary {
      min-height: var(--tap);
      margin-bottom: var(--sp-2);
      cursor: pointer;
    }
    .block > summary::after {
      content: '▸';
      margin-left: auto;
      font-size: var(--fs-md);
    }
    .block[open] > summary::after {
      content: '▾';
    }
  }
  .item + .item {
    margin-top: var(--sp-3);
  }
  .item-head {
    margin: 0 0 var(--sp-1);
    font-weight: 600;
  }
  .ports {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 16rem), 1fr));
    gap: var(--sp-3) var(--sp-5);
  }
  .ports .item + .item {
    margin-top: 0;
  }
  .kv {
    font-size: var(--fs-sm);
  }
  .id {
    overflow-wrap: anywhere;
  }
  .minis {
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
  }
  .minis .chip {
    font-size: var(--fs-xs);
  }
  .raw {
    margin-left: var(--sp-1);
    padding: 0 0.3rem;
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .alarms-row {
    margin-top: var(--sp-4);
    font-size: var(--fs-sm);
  }
  .alarm {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .alarm + .alarm {
    margin-top: var(--sp-1);
  }
  .alarm-desc {
    display: block;
    font-size: var(--fs-xs);
  }
</style>
