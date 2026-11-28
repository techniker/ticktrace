<script lang="ts">
  // The receiver's sky: a polar plot with north up and east right, the
  // horizon on the outer ring and the zenith in the centre (rings at 0°,
  // 30° and 60° elevation). Each satellite is a dot coloured by C/N0 on the
  // Meinberg scale (red 25 dB-Hz, yellow, green 50 dB-Hz and above; grey
  // when not locked) and labelled with its constellation letter and
  // number. Colour is not the only cue: the list below names every
  // satellite with its values, and unlocked satellites are drawn hollow.
  import type { SkySat } from './api';
  import { CN0_MAX, CN0_MIN, cn0Colour, polar, satLabel, systemName } from './deviceapi';

  let { satellites, testid = 'skyplot' }: { satellites: SkySat[]; testid?: string } = $props();

  const R = 100;
  const C = 120;
  const rings = [0, 30, 60].map((el) => ({ el, r: (R * (90 - el)) / 90 }));
  const dots = $derived(
    satellites.map((s) => {
      const p = polar(s.azimuth_deg, s.elevation_deg, R);
      return { s, x: C + p.x, y: C + p.y, fill: cn0Colour(s.cn0_dbhz, s.locked), label: satLabel(s) };
    }),
  );
  const locked = $derived(satellites.filter((s) => s.locked).length);
  const stops = [0, 0.25, 0.5, 0.75, 1].map((t) => ({ t, c: cn0Colour(CN0_MIN + t * (CN0_MAX - CN0_MIN), true) }));
</script>

<figure class="sky" data-testid={testid}>
  <svg viewBox="0 0 240 240" role="img" aria-label="Skyplot: {satellites.length} satellites, {locked} locked">
    <title>Skyplot: {satellites.length} satellites, {locked} locked</title>
    {#each rings as ring (ring.el)}
      <circle class="ring" cx={C} cy={C} r={ring.r} />
      <text class="ring-label" x={C + 2} y={C - ring.r + 9}>{ring.el}°</text>
    {/each}
    <line class="axis" x1={C} y1={C - R} x2={C} y2={C + R} />
    <line class="axis" x1={C - R} y1={C} x2={C + R} y2={C} />
    <text class="dir" x={C} y={C - R - 6} text-anchor="middle">N</text>
    <text class="dir" x={C + R + 7} y={C + 4} text-anchor="middle">E</text>
    <text class="dir" x={C} y={C + R + 14} text-anchor="middle">S</text>
    <text class="dir" x={C - R - 7} y={C + 4} text-anchor="middle">W</text>
    {#each dots as d (d.label + d.s.system)}
      <g data-testid="sky-sat" data-locked={d.s.locked} data-sat={d.label}>
        <circle class="sat" class:unlocked={!d.s.locked} cx={d.x} cy={d.y} r="5" fill={d.s.locked ? d.fill : 'none'} stroke={d.s.locked ? undefined : d.fill} />
        <text class="sat-label" x={d.x + 6.5} y={d.y + 3}>{d.label}</text>
        <title>{`${systemName(d.s.system)} ${d.s.sv}: azimuth ${d.s.azimuth_deg}°, elevation ${d.s.elevation_deg}°, C/N0 ${d.s.cn0_dbhz} dB-Hz${d.s.locked ? '' : ', not locked'}`}</title>
      </g>
    {/each}
  </svg>
  <figcaption>
    <svg class="scale" viewBox="0 0 50 8" aria-hidden="true">
      {#each stops as st, i (st.t)}<rect x={i * 10} y="0" width="10" height="8" fill={st.c} />{/each}
    </svg>
    <span>C/N0 {CN0_MIN} → {CN0_MAX}+ dB-Hz</span>
    <span class="nw"><span class="hollow" aria-hidden="true"></span> not locked</span>
  </figcaption>
</figure>

<style>
  .sky {
    margin: 0;
    max-width: 22rem;
    width: 100%;
  }
  svg {
    display: block;
    width: 100%;
    height: auto;
    font-family: 'JetBrains Mono', ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  }
  .ring {
    fill: none;
    stroke: var(--rule);
    stroke-width: 1;
  }
  .axis {
    stroke: var(--rule);
    stroke-width: 0.75;
    stroke-dasharray: 2 3;
  }
  .ring-label {
    fill: var(--text-muted);
    font-size: 7px;
  }
  .dir {
    fill: var(--text-muted);
    font-size: 10px;
    font-weight: 700;
  }
  .sat {
    stroke: var(--text);
    stroke-width: 0.75;
  }
  .sat.unlocked {
    stroke-width: 1.5;
  }
  .sat-label {
    fill: var(--text);
    font-size: 7.5px;
    paint-order: stroke;
    stroke: var(--surface);
    stroke-width: 2px;
  }
  figcaption {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 0.25rem 0.75rem;
    color: var(--text-muted);
    font-size: 0.8em;
    margin-top: 0.25rem;
  }
  .scale {
    display: inline-block;
    width: 4.5rem;
    height: 0.6rem;
    border: 1px solid var(--rule);
  }
  .hollow {
    display: inline-block;
    width: 0.6rem;
    height: 0.6rem;
    border-radius: 50%;
    border: 1.5px solid #9ca3af;
    vertical-align: -0.05rem;
  }
  .nw {
    white-space: nowrap;
  }
</style>
