<script lang="ts">
  // The signal environment of the server page (gnss-env): the current
  // interference index per frequency group, an open event, the sky map of
  // the C/N0 deficit, the index over the window with the −6 dB line, the
  // events, the spoofing hints, the worst cells and satellites and the data
  // coverage. Every figure is a deviation from this site's own normal; the
  // texts say what deviated, never what caused it. While the baseline is
  // being learnt only the learning state and the hints are shown.
  import type { GnssEnv, GnssWindow } from './api';
  import CardChart from './charts/CardChart.svelte';
  import { apiCardSeries } from './charts/card';
  import { nsToMs, relTime, utcString } from './format';
  import {
    cellRange,
    cellText,
    classText,
    coverageText,
    eventDuration,
    eventFacts,
    groupLabel,
    hintStatusText,
    hintTone,
    indexTone,
    learningText,
    repeatText,
    satName,
    signedDB,
  } from './gnssenv';
  import SkyMap from './SkyMap.svelte';
  import { toneShape } from './status';
  import Chip from './ui/Chip.svelte';
  import Note from './ui/Note.svelte';
  import Segmented from './ui/Segmented.svelte';

  let {
    env,
    window = $bindable('1d'),
    now,
    onwindow,
  }: { env: GnssEnv; window?: GnssWindow; now: number; onwindow?: (w: GnssWindow) => void } = $props();

  const WINDOWS: { value: GnssWindow; label: string }[] = [
    { value: '1d', label: '1 day' },
    { value: '7d', label: '7 days' },
    { value: '14d', label: '14 days' },
  ];
  const WINDOW_S: Record<GnssWindow, number> = { '1d': 86400, '7d': 7 * 86400, '14d': 14 * 86400 };
  const EVENTS_SHOWN = 5;

  let showAll = $state(false);
  const events = $derived(showAll ? env.events : env.events.slice(0, EVENTS_SHOWN));
  const open = $derived(env.active_event);
  const thr = $derived(env.thresholds.open_db ?? -6);
  const xMax = $derived(now / 1000);
  const xMin = $derived(xMax - WINDOW_S[window]);
  const series = $derived.by(() => {
    const s = env.timeline.series.filter((x) => x.points.length > 0);
    if (s.length === 0) return null;
    const order = ['l1', 'g1', 'b1'];
    const sorted = [...s].sort((a, b) => order.indexOf(a.idx) - order.indexOf(b.idx));
    return { ...apiCardSeries(sorted, 'dB', 0.5, groupLabel), threshold: thr };
  });
  const bucketText = $derived(env.timeline.bucket_s <= 60 ? 'per minute' : `lowest per ${Math.round(env.timeline.bucket_s / 60)} min`);
  const worstCells = $derived(env.sky?.worst_cells ?? []);
  const worstSats = $derived(env.sky?.worst_sats ?? []);
</script>

<section class="sigenv" data-testid="signal-env" aria-labelledby="sigenv-h">
  <div class="sub-head">
    <h3 id="sigenv-h">Signal environment</h3>
    <Segmented options={WINDOWS} bind:value={window} label="Window" testid="sigenv-window" onchange={(w) => onwindow?.(w)} />
  </div>
  <p class="lede">
    C/N0 compared with this site's own normal. These are indicators of a deviation, not proof of interference,
    multipath or spoofing.
  </p>

  {#if open}
    <Note kind="warn" testid="sigenv-active" role="status">
      <strong>{open.title}</strong> (started {relTime(nsToMs(open.start_ns), now)}): {open.summary}{eventFacts(open)
        ? `; ${eventFacts(open)}`
        : ''}.
    </Note>
  {/if}

  {#if !env.learning.ready}
    <Note kind="info" testid="sigenv-learning">{learningText(env.learning)} The index, the events and the sky map follow once the baseline exists.</Note>
  {:else}
    {#if env.current}
      <ul class="chips now" data-testid="sigenv-current" aria-label="Interference index now">
        {#each env.current.groups as g (g.group)}
          <Chip tag="li" tone={indexTone(g.index_db, env.thresholds)} title={g.name} testid="sigenv-group-{g.group.toLowerCase()}">
            <span class="k">{g.group}</span>
            {g.index_db === null ? 'too few satellites' : `${signedDB(g.index_db)} · ${g.sats} sats`}
          </Chip>
        {/each}
      </ul>
      <p class="meta" title={utcString(nsToMs(env.current.t_ns))}>index of the poll {relTime(nsToMs(env.current.t_ns), now)}; 0 dB is this site's normal</p>
    {/if}

    <div class="egrid">
      <div class="map">
        <p class="group-label">Sky map <span class="count">C/N0 below clear sky</span></p>
        {#if env.sky && env.sky.cells.length > 0}
          <SkyMap cells={env.sky.cells} />
        {:else}
          <p class="muted">No sky map for this window yet.</p>
        {/if}
      </div>
      <figure class="graph">
        <figcaption>Interference index <span class="muted">· dB against normal, {bucketText}, UTC; dashed: {thr} dB</span></figcaption>
        {#if series}
          <CardChart {series} {xMin} {xMax} height={170} testid="sigenv-timeline" label="Interference index per frequency group over the window" />
        {:else}
          <p class="muted" data-testid="sigenv-timeline-empty">No index values in this window.</p>
        {/if}
      </figure>
    </div>
  {/if}

  <div class="cols">
    {#if env.learning.ready}
      <div class="col" data-testid="sigenv-events">
        <p class="group-label">Events <span class="count">{env.events.length} in this window</span></p>
        {#if env.events.length === 0}
          <p class="muted">None: no frequency group stayed at or below {thr} dB for {env.thresholds.open_count ?? 3} observations.</p>
        {:else}
          <ul class="list">
            {#each events as e (e.id)}
              <li data-testid="sigenv-event" data-open={e.open}>
                <span class="swatch tone-warn" data-shape="triangle" aria-hidden="true"></span>
                <span>
                  <span class="ev-title">{e.title}</span>{#if e.open}<span class="muted"> · ongoing</span>{/if}
                  <span class="ev-sub">{e.summary}{eventFacts(e) ? `; ${eventFacts(e)}` : ''}</span>
                  <span class="ev-sub muted" title={utcString(nsToMs(e.start_ns))}>{utcString(nsToMs(e.start_ns))} · {eventDuration(e, now)}</span>
                </span>
              </li>
            {/each}
          </ul>
          {#if env.events.length > EVENTS_SHOWN}
            <button class="btn" data-kind="plain" type="button" onclick={() => (showAll = !showAll)} data-testid="sigenv-events-all">
              {showAll ? 'Show fewer' : `Show all ${env.events.length}`}
            </button>
          {/if}
        {/if}
      </div>
    {/if}

    <div class="col" data-testid="sigenv-hints">
      <p class="group-label">Spoofing hints</p>
      <ul class="list">
        {#each env.hints as h (h.key)}
          <li data-testid="sigenv-hint" data-key={h.key} data-status={h.status}>
            <span class="swatch tone-{hintTone(h)}" data-shape={toneShape(hintTone(h))} aria-hidden="true"></span>
            <span>
              <span class="ev-title">{h.title}</span>: {hintStatusText(h)}
              <span class="ev-sub muted">{h.detail}</span>
            </span>
          </li>
        {/each}
      </ul>
    </div>
  </div>

  {#if env.learning.ready && (worstCells.length > 0 || worstSats.length > 0 || env.sky)}
    <div class="cols">
      <div class="col">
        <p class="group-label">Weakest sky cells</p>
        {#if worstCells.length > 0}
          <div class="scroll-x">
            <table class="tbl" data-testid="sigenv-worst-cells">
              <thead><tr><th scope="col">elevation</th><th scope="col">azimuth</th><th scope="col">deficit</th><th scope="col">locked</th><th scope="col">kind</th></tr></thead>
              <tbody>
                {#each worstCells as c (c.el_bin * 100 + c.az_bin)}
                  {@const r = cellRange(c)}
                  <tr title={cellText(c)}>
                    <td>{r.el0}–{r.el1}°</td><td>{r.az0}–{r.az1}°</td><td>{c.deficit_db?.toFixed(1)} dB</td><td>{Math.round(c.lock_ratio * 100)} %</td><td>{classText(c.class) || '—'}</td>
                  </tr>
                {/each}
              </tbody>
            </table>
          </div>
        {:else}
          <p class="muted">No cell stands out.</p>
        {/if}
        {#if env.sky}
          <p class="small muted" data-testid="sigenv-repeat">Sidereal repeatability: {repeatText(env.sky.repeatability)}.</p>
        {/if}
      </div>
      <div class="col">
        <p class="group-label">Weakest satellites <span class="count">median against normal</span></p>
        {#if worstSats.length > 0}
          <div class="scroll-x">
            <table class="tbl" data-testid="sigenv-worst-sats">
              <thead><tr><th scope="col">satellite</th><th scope="col">median</th><th scope="col">observations</th></tr></thead>
              <tbody>
                {#each worstSats as s (s.system + s.sv)}
                  <tr><td>{satName(s)}</td><td>{signedDB(s.median_db)}</td><td>{s.n.toLocaleString('en')}</td></tr>
                {/each}
              </tbody>
            </table>
          </div>
        {:else}
          <p class="muted">No satellite stands out.</p>
        {/if}
      </div>
    </div>
  {/if}

  {#if env.sky}
    <p class="coverage small muted" data-testid="sigenv-coverage">Data: {coverageText(env.sky.coverage)} The receiver reports C/N0 in whole dB-Hz once per poll; residuals are raw device values.</p>
  {/if}
</section>

<style>
  .sigenv {
    min-width: 0;
  }
  .sub-head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: var(--sp-2) var(--sp-4);
    margin-bottom: var(--sp-2);
    padding-bottom: var(--sp-2);
    border-bottom: 1px solid var(--rule);
  }
  h3 {
    margin: 0;
    font-size: var(--fs-md);
    font-weight: 600;
  }
  .lede {
    margin: 0 0 var(--sp-3);
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
  .meta {
    margin: var(--sp-1) 0 0;
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .now {
    margin: 0;
  }
  .egrid {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--sp-5);
    margin-top: var(--sp-4);
    align-items: start;
  }
  @media (min-width: 720px) {
    .egrid {
      grid-template-columns: minmax(0, 18rem) minmax(0, 1fr);
    }
  }
  .map :global(.skymap) {
    margin-inline: auto;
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
  .count {
    margin-left: var(--sp-2);
    font-weight: 400;
    letter-spacing: 0;
    text-transform: none;
  }
  .cols {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 20rem), 1fr));
    gap: var(--sp-4) var(--sp-5);
    margin-top: var(--sp-5);
  }
  .col {
    min-width: 0;
  }
  .list {
    display: grid;
    gap: var(--sp-2);
    margin: 0 0 var(--sp-2);
    padding: 0;
    list-style: none;
    font-size: var(--fs-sm);
  }
  .list li {
    display: flex;
    align-items: baseline;
    gap: var(--sp-2);
  }
  .ev-title {
    font-weight: 600;
  }
  .ev-sub {
    display: block;
    font-size: var(--fs-xs);
  }
  .tbl {
    width: 100%;
    border-collapse: collapse;
    font-size: var(--fs-sm);
    font-variant-numeric: tabular-nums;
  }
  .tbl th,
  .tbl td {
    padding: 0.2rem var(--sp-2) 0.2rem 0;
    border-bottom: 1px solid var(--rule);
    text-align: left;
    white-space: nowrap;
  }
  .tbl th {
    color: var(--text-muted);
    font-weight: 400;
    font-size: var(--fs-xs);
  }
  .coverage {
    margin: var(--sp-4) 0 0;
  }
</style>
