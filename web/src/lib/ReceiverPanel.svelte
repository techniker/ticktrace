<script lang="ts">
  // The server page's receiver section (row 3 of the Device panel), from the
  // device's meinbergOS REST API: operation and clock state, the antenna,
  // satellites per constellation with the numbers of those used, the
  // skyplot with C/N0 per satellite, and the device series of the last
  // hour. The API's system data is in the panel's System block. Each part
  // appears only when the API serves it (the administrator can keep a
  // group private; identifiers and position follow the server's flags),
  // and nothing is shown when the data is older than three poll intervals.
  import type { ApiSeries, DeviceApi } from './api';
  import CardChart from './charts/CardChart.svelte';
  import { apiCardSeries } from './charts/card';
  import Cn0Bars from './Cn0Bars.svelte';
  import { antennaTone, clockTone, freshApi, num, satSystems, systemName } from './deviceapi';
  import { nsToMs, relTime, utcString } from './format';
  import Skyplot from './Skyplot.svelte';
  import { toneShape } from './status';

  let {
    deviceApi,
    temp = null,
    sats = null,
    cn0 = null,
    now,
  }: {
    deviceApi: DeviceApi | null | undefined;
    temp?: ApiSeries[] | null;
    sats?: ApiSeries[] | null;
    cn0?: ApiSeries[] | null;
    now: number;
  } = $props();

  const api = $derived(freshApi(deviceApi));
  const s = $derived(api?.snapshot ?? null);
  const rcv = $derived(s?.receiver ?? null);
  const systems = $derived(satSystems(s));
  const ant = $derived(s?.antenna ?? null);
  const ids = $derived(s?.identifiers ?? null);
  const sky = $derived(s?.skyplot?.satellites ?? null);
  const xMax = $derived(now / 1000);
  const xMin = $derived(xMax - 3600);
  const has = (x: ApiSeries[] | null) => !!x && x.some((v) => v.points.length > 0);
  const tempS = $derived(has(temp) ? apiCardSeries(temp!, '°C', 0.1, () => 'antenna') : null);
  const satsS = $derived.by(() => {
    const per = (sats ?? []).filter((x) => x.idx !== 'total' && x.points.some((p) => p.v > 0));
    return per.length > 0 ? apiCardSeries(per, 'used', 1, (i) => systemName(i.toUpperCase())) : null;
  });
  const cn0S = $derived(has(cn0) ? apiCardSeries(cn0!, 'dB-Hz', 0.1, (i) => systemName(i.toUpperCase())) : null);
</script>

{#if api && s}
  <section class="receiver" data-testid="receiver-panel" aria-labelledby="rcv-h">
    <div class="sub-head">
      <h3 id="rcv-h">Receiver</h3>
      <span class="meta" title={utcString(nsToMs(api.t_ns))}>polled {relTime(nsToMs(api.t_ns), now)}</span>
    </div>

    <div class="rgrid" class:has-sky={!!sky}>
      <div class="facts">
        {#if rcv}
          <dl class="kv">
            {#if rcv.model}<dt>receiver</dt><dd>{rcv.model}</dd>{/if}
            {#if rcv.operation_mode}<dt>operation</dt><dd data-testid="rcv-opmode">{rcv.operation_mode}</dd>{/if}
            {#if rcv.clock_state}
              <dt>clock state</dt>
              <dd>
                <span class="label tone-{clockTone(rcv.clock_state)}"
                  ><span class="swatch" data-shape={toneShape(clockTone(rcv.clock_state))} aria-hidden="true"></span
                  ><span data-testid="rcv-clock">{rcv.clock_state}</span></span
                >{rcv.master_ref ? ` · ${rcv.master_ref}` : ''}
              </dd>
            {/if}
            {#if rcv.estimated_quality}<dt>estimated quality</dt><dd data-testid="rcv-quality">{rcv.estimated_quality}</dd>{/if}
            {#if rcv.holdover_state}<dt>holdover</dt><dd>{rcv.holdover_state}</dd>{/if}
            {#if rcv.oscillator}
              <dt>oscillator</dt>
              <dd data-testid="rcv-osc">
                {rcv.oscillator.type ?? '—'}{rcv.oscillator.warmed_up === true ? ', warmed up' : rcv.oscillator.warmed_up === false ? ', warming up' : ''}
                {#if rcv.oscillator.dac_fine !== undefined}<span class="muted nw"> · DAC {rcv.oscillator.dac_fine}{rcv.oscillator.dac_calibration !== undefined ? ` (cal. ${rcv.oscillator.dac_calibration})` : ''}</span>{/if}
              </dd>
            {/if}
          </dl>
          {#if rcv.clock_state_details && rcv.clock_state_details.length > 0}
            <ul class="details" data-testid="rcv-details" aria-label="clock state details">
              {#each rcv.clock_state_details as d (d)}<li>{d}</li>{/each}
            </ul>
          {/if}
        {/if}

        {#if ant}
          <p class="group-label">Antenna</p>
          <dl class="kv">
            <dt>status</dt>
            <dd>
              <span class="label tone-{antennaTone(ant.status)}"
                ><span class="swatch" data-shape={toneShape(antennaTone(ant.status))} aria-hidden="true"></span
                ><span data-testid="rcv-antenna">{ant.status || '—'}</span></span
              >
            </dd>
            {#each ant.details ?? [] as d, i (i)}
              {#if d.temp_c !== undefined}<dt>temperature</dt><dd data-testid="rcv-antenna-temp">{num(d.temp_c)} °C</dd>{/if}
              {#if d.supply_voltage_v !== undefined || d.supply_current_ma !== undefined}
                <dt>supply</dt>
                <dd data-testid="rcv-antenna-supply">{d.supply_voltage_v !== undefined ? `${num(d.supply_voltage_v, 3)} V` : '—'} · {d.supply_current_ma !== undefined ? `${num(d.supply_current_ma, 2)} mA` : '—'}</dd>
              {/if}
              {#if d.delays && d.delays.length > 0}<dt>cable delay</dt><dd>{d.delays.join(' / ')}</dd>{/if}
              {#if d.gains_db && d.gains_db.length > 0}<dt>gain</dt><dd>{d.gains_db.map((g) => `${g} dB`).join(' / ')}</dd>{/if}
              {#if d.center_frequency}<dt>center frequency</dt><dd>{d.center_frequency}</dd>{/if}
              {#if d.output_frequency}<dt>output frequency</dt><dd>{d.output_frequency}</dd>{/if}
              {#if d.software_revision}<dt>software revision</dt><dd>{d.software_revision}</dd>{/if}
            {/each}
            {#if ant.short_circuit !== undefined || ant.connected !== undefined}
              <dt>short / open</dt>
              <dd>{ant.short_circuit ? 'short circuit' : 'no short'} · {ant.connected === false ? 'not connected' : 'connected'}</dd>
            {/if}
            {#if ids?.antenna_serials && ids.antenna_serials.length > 0}
              <dt>serial</dt><dd data-testid="rcv-antenna-serial">{ids.antenna_serials.join(', ')}</dd>
            {/if}
          </dl>
        {/if}

        {#if s.position}
          <p class="group-label">Position</p>
          <p class="pos" data-testid="rcv-position">
            {s.position.latitude_deg !== undefined ? `${num(s.position.latitude_deg, 5)}°` : ''}
            {s.position.longitude_deg !== undefined ? `${num(s.position.longitude_deg, 5)}°` : ''}{s.position.altitude_m !== undefined ? `, ${num(s.position.altitude_m, 0)} m` : ''}
          </p>
        {/if}

        {#if rcv && systems.length > 0}
          <p class="group-label">
            Satellites
            {#if rcv.satellites?.total_used !== undefined}<span class="count">{rcv.satellites.total_used} used of {rcv.satellites.total_in_view ?? '—'} in view</span>{/if}
          </p>
          <div class="systems" data-testid="rcv-systems">
            {#each systems as sy (sy.type)}
              <div class="system" data-testid="rcv-system-{sy.type.toLowerCase()}">
                <span class="sys-name">{systemName(sy.type)}</span>
                <span class="nw sys-count" data-testid="rcv-count">{sy.used} used / {sy.in_view} in view</span>
                {#if sy.in_view > 0}
                  <span class="meter" aria-hidden="true"><span style:width="{Math.min(100, (100 * sy.used) / sy.in_view)}%"></span></span>
                {/if}
                {#if sy.used_ids.length > 0}
                  <ul class="ids" aria-label="{systemName(sy.type)} satellites used" data-testid="rcv-ids">
                    {#each sy.used_ids as id (id)}<li>{id}</li>{/each}
                  </ul>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </div>

      {#if sky}
        <div class="sky">
          <p class="group-label">Sky <span class="count">{sky.length} satellites tracked</span></p>
          <Skyplot satellites={sky} />
        </div>
        <div class="cn0">
          <p class="group-label">C/N0 per satellite</p>
          <Cn0Bars satellites={sky} />
        </div>
      {/if}
    </div>

    {#if tempS || satsS || cn0S}
      <div class="graphs">
        {#if satsS}
          <figure class="graph">
            <figcaption>Satellites used per constellation <span class="muted">· last hour, UTC</span></figcaption>
            <CardChart series={satsS} {xMin} {xMax} height={150} testid="rcv-chart-sats" label="Satellites used per constellation over the last hour" />
          </figure>
        {/if}
        {#if cn0S}
          <figure class="graph">
            <figcaption>Mean C/N0 of locked satellites <span class="muted">· dB-Hz, last hour</span></figcaption>
            <CardChart series={cn0S} {xMin} {xMax} height={150} testid="rcv-chart-cn0" label="Mean C/N0 of the locked satellites per constellation over the last hour" />
          </figure>
        {/if}
        {#if tempS}
          <figure class="graph">
            <figcaption>Antenna temperature <span class="muted">· °C, last hour</span></figcaption>
            <CardChart series={tempS} {xMin} {xMax} height={150} testid="rcv-chart-temp" label="Antenna board temperature over the last hour" />
          </figure>
        {/if}
      </div>
    {/if}
  </section>
{/if}

<style>
  .receiver {
    min-width: 0;
  }
  .sub-head {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    justify-content: space-between;
    gap: var(--sp-1) var(--sp-4);
    margin-bottom: var(--sp-3);
    padding-bottom: var(--sp-2);
    border-bottom: 1px solid var(--rule);
  }
  h3 {
    margin: 0;
    font-size: var(--fs-md);
    font-weight: 600;
  }
  .meta {
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
  .rgrid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--sp-5);
    align-items: start;
  }
  @media (min-width: 720px) {
    .rgrid.has-sky {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
    .rgrid.has-sky .facts {
      grid-column: 1 / -1;
    }
  }
  @media (min-width: 1100px) {
    .rgrid.has-sky {
      grid-template-columns: minmax(0, 1.25fr) minmax(0, 18rem) minmax(0, 1fr);
    }
    .rgrid.has-sky .facts {
      grid-column: auto;
    }
  }
  .facts > .group-label {
    margin-top: var(--sp-4);
  }
  .facts > :first-child {
    margin-top: 0;
  }
  .kv {
    font-size: var(--fs-sm);
  }
  .count {
    margin-left: var(--sp-2);
    font-weight: 400;
    letter-spacing: 0;
    text-transform: none;
  }
  .pos {
    margin: 0;
    font-size: var(--fs-sm);
  }
  .details {
    margin: var(--sp-2) 0 0;
    padding-left: 1.1rem;
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .systems {
    display: grid;
    gap: var(--sp-2);
    font-size: var(--fs-sm);
  }
  .system {
    display: grid;
    grid-template-columns: 5.5rem minmax(0, max-content) 4.5rem;
    align-items: center;
    gap: var(--sp-1) var(--sp-3);
    padding-bottom: var(--sp-2);
    border-bottom: 1px solid var(--rule);
  }
  .system:last-child {
    border-bottom: 0;
  }
  .sys-name {
    font-weight: 600;
  }
  .meter {
    width: 100%;
    height: 0.45rem;
  }
  .ids {
    grid-column: 1 / -1;
    display: flex;
    flex-wrap: wrap;
    gap: var(--sp-1);
    margin: 0;
    padding: 0;
    list-style: none;
    font-size: var(--fs-xs);
  }
  .ids li {
    min-width: 1.8rem;
    padding: 0 0.3rem;
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    background: var(--surface-2);
    text-align: center;
  }
  .sky :global(.sky) {
    max-width: min(100%, 18rem);
    margin-inline: auto;
  }
  .label {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .graphs {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 18rem), 1fr));
    gap: var(--sp-4);
    margin-top: var(--sp-5);
  }
  .graph {
    margin: 0;
    min-width: 0;
  }
  figcaption {
    margin-bottom: var(--sp-1);
    font-size: var(--fs-sm);
    font-weight: 600;
  }
  figcaption .muted {
    font-weight: 400;
  }
</style>
