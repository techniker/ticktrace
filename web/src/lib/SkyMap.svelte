<script lang="ts">
  // The signal environment's sky map: a polar heatmap in the skyplot's
  // geometry (north up, east right, the horizon on the outer ring, the
  // zenith in the centre, rings at 0°, 30° and 60° elevation). Each sky cell
  // (5° elevation × 10° azimuth) is filled by how far its median C/N0 lies
  // below the clear-sky reference of its elevation, in the sequential
  // palette of the theme. Obstruction-like cells are outlined solid,
  // multipath-like cells dashed; cells with too few observations are only
  // outlined. Pointing at or tapping a cell shows its values below the map;
  // the same values are in each cell's title, and the worst cells are
  // listed as text next to the map.
  import { onMount } from 'svelte';
  import type { GnssCell } from './api';
  import { binLabels, cellPath, cellText, deficitBin } from './gnssenv';
  import { SEQUENTIAL, currentTheme, onThemeChange, type ThemeName } from './palette';

  let { cells, testid = 'sky-map' }: { cells: GnssCell[]; testid?: string } = $props();

  const R = 100;
  const C = 120;
  const rings = [0, 30, 60].map((el) => ({ el, r: (R * (90 - el)) / 90 }));
  let theme = $state<ThemeName>('dark');
  onMount(() => {
    theme = currentTheme();
    return onThemeChange(() => (theme = currentTheme()));
  });
  const shapes = $derived(
    cells.map((c) => ({
      c,
      d: cellPath(c, R, C, C),
      bin: c.deficit_db === null || c.thin ? -1 : deficitBin(c.deficit_db),
      text: cellText(c),
    })),
  );
  const labels = binLabels();
  let sel = $state<number | null>(null);
  const selText = $derived(sel !== null && shapes[sel] ? shapes[sel].text : null);
  const judged = $derived(shapes.filter((s) => s.bin >= 0).length);
</script>

<figure class="skymap" data-testid={testid}>
  <svg
    viewBox="0 0 240 240"
    role="img"
    aria-label="Sky map of the C/N0 deficit: {judged} of {cells.length} sky cells judged"
    onpointerleave={() => (sel = null)}
  >
    <title>Sky map of the C/N0 deficit against the clear-sky reference</title>
    {#each shapes as s, i (s.c.el_bin * 100 + s.c.az_bin)}
      <path
        class="cell"
        class:thin={s.bin < 0}
        class:obstruction={s.c.class === 'obstruction'}
        class:multipath={s.c.class === 'multipath'}
        class:sel={sel === i}
        d={s.d}
        fill={s.bin >= 0 ? SEQUENTIAL[theme][s.bin] : 'none'}
        data-testid="sky-cell"
        data-bin={s.bin}
        data-class={s.c.class ?? ''}
        role="presentation"
        onpointerenter={() => (sel = i)}
        onclick={() => (sel = i)}
      ><title>{s.text}</title></path>
    {/each}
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
  </svg>
  <figcaption>
    <span class="legend" data-testid="sky-map-legend">
      <span class="lk">deficit, dB</span>
      {#each labels as l, i (l)}<span class="step"><span class="sw" style:background={SEQUENTIAL[theme][i]}></span>{l}</span>{/each}
    </span>
    <span class="legend">
      <span class="step"><span class="sw out solid"></span>obstruction-like</span>
      <span class="step"><span class="sw out dashed"></span>multipath-like</span>
      <span class="step"><span class="sw out thin-sw"></span>too few observations</span>
    </span>
    <span class="readout" data-testid="sky-map-readout" aria-live="polite">{selText ?? 'Point at or tap a cell for its values.'}</span>
  </figcaption>
</figure>

<style>
  .skymap {
    margin: 0;
    width: 100%;
    max-width: 22rem;
  }
  svg {
    display: block;
    width: 100%;
    height: auto;
    touch-action: manipulation;
    font-family: var(--font-mono);
  }
  .cell {
    stroke: var(--surface);
    stroke-width: 0.4;
    cursor: pointer;
  }
  .cell.thin {
    stroke: var(--rule);
    stroke-width: 0.5;
    stroke-dasharray: 1 1.5;
  }
  .cell.obstruction,
  .cell.multipath {
    stroke: var(--text);
    stroke-width: 1.1;
  }
  .cell.multipath {
    stroke-dasharray: 2 1.5;
  }
  .cell.sel {
    stroke: var(--accent);
    stroke-width: 1.6;
    stroke-dasharray: none;
  }
  .ring {
    fill: none;
    stroke: var(--rule);
    stroke-width: 1;
    pointer-events: none;
  }
  .axis {
    stroke: var(--rule);
    stroke-width: 0.75;
    stroke-dasharray: 2 3;
    pointer-events: none;
  }
  .ring-label {
    fill: var(--text-muted);
    font-size: 7px;
    pointer-events: none;
  }
  .dir {
    fill: var(--text-muted);
    font-size: 10px;
    font-weight: 700;
  }
  figcaption {
    display: grid;
    gap: var(--sp-1);
    margin-top: var(--sp-1);
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .legend {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: var(--sp-1) var(--sp-3);
  }
  .lk {
    font-weight: 600;
  }
  .step {
    display: inline-flex;
    align-items: center;
    gap: 0.3rem;
    white-space: nowrap;
  }
  .sw {
    display: inline-block;
    width: 0.8rem;
    height: 0.8rem;
    border: 1px solid var(--rule);
    border-radius: 2px;
  }
  .sw.out {
    background: transparent;
    border: 1.5px solid var(--text);
  }
  .sw.dashed {
    border-style: dashed;
  }
  .sw.thin-sw {
    border: 1px dotted var(--text-muted);
  }
  .readout {
    min-height: 2.4em;
    color: var(--text);
  }
</style>
