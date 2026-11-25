<script lang="ts">
  // Analog dial: 60 minute ticks with bold 5-minute ticks, hour and minute
  // hands (white on the dark dial, solid dark on the light dial), a plain red
  // needle for the seconds (no disc), a blue centre cap and a digital readout
  // inside the dial. The dial follows the theme.
  import type { AnalogMode } from './dashboard';
  import type { Frame } from './clockframe';
  import { hms, utcParts, zoneInfo, zoneLabel, zonedParts } from './time';

  let { frame, tz, mode = 'sweep', seconds = true }: { frame: Frame; tz: string; mode?: AnalogMode; seconds?: boolean } =
    $props();

  const TICKS = Array.from({ length: 60 }, (_, i) => ({ a: i * 6, bold: i % 5 === 0 }));
  const scratch = utcParts(0);

  const view = $derived.by(() => {
    if (!Number.isFinite(frame.ms)) return { h: 0, m: 0, s: 0, text: seconds ? '--:--:--' : '--:--', zone: tz };
    const p = zonedParts(frame.ms, tz, scratch);
    const s = p.second + (mode === 'sweep' ? p.millisecond / 1000 : 0);
    return {
      s: s * 6,
      m: (p.minute + s / 60) * 6,
      h: ((p.hour % 12) + p.minute / 60 + p.second / 3600) * 30,
      text: hms(p, seconds, false),
      zone: zoneLabel(zoneInfo(frame.ms, tz)),
    };
  });
</script>

<svg
  class="analog"
  class:dim={!frame.corrected}
  viewBox="-100 -100 200 200"
  data-testid="analog"
  data-mode={mode}
  role="img"
  aria-label="Analog clock, {view.text} {view.zone}"
>
  <circle class="dial" r="98" />
  {#each TICKS as t (t.a)}
    <line class="tick" class:bold={t.bold} y1="-93" y2={t.bold ? -80 : -87} transform="rotate({t.a})" />
  {/each}
  <g class="hands">
    <path class="hand" d="M -3 12 L -2 -52 L 2 -52 L 3 12 Z" transform="rotate({view.h})" />
    <path class="hand" d="M -2.2 14 L -1.3 -80 L 1.3 -80 L 2.2 14 Z" transform="rotate({view.m})" />
  </g>
  <!-- Readout plate: above the hour and minute hands so they never hide it,
       below the seconds hand and the cap; its top (y 26) stays clear of the cap. -->
  <g class="plate" data-testid="readout-plate">
    <rect x="-34" y="26" width="68" height="30" />
    <text class="inner" y="40" data-testid="inner-readout">{view.text}</text>
    <text class="inner-zone" y="51">{view.zone}</text>
  </g>
  <g class="hands">
    {#if seconds}
      <line class="second" y1="20" y2="-88" transform="rotate({view.s})" data-testid="second-hand" />
    {/if}
  </g>
  <circle class="cap" r="3.6" data-testid="cap" />
</svg>

<style>
  .analog {
    display: block;
    width: 100%;
    height: auto;
    aspect-ratio: 1;
  }
  .dial {
    fill: var(--dial);
    stroke: var(--rule);
    stroke-width: 1;
    vector-effect: non-scaling-stroke;
  }
  .tick {
    stroke: var(--dial-tick);
    stroke-width: 1;
  }
  .tick.bold {
    stroke-width: 3.2;
  }
  .plate rect {
    fill: var(--dial);
    stroke: var(--rule);
    stroke-width: 1;
    vector-effect: non-scaling-stroke;
  }
  .inner,
  .inner-zone {
    fill: var(--text);
    font-family: var(--font-mono);
    font-variant-numeric: tabular-nums;
    text-anchor: middle;
  }
  .inner {
    font-size: 11px;
    font-weight: 600;
  }
  .inner-zone {
    fill: var(--text-muted);
    font-size: 6px;
  }
  .hand {
    fill: var(--hand);
    stroke: var(--hand-edge);
    stroke-width: 0.6;
    stroke-linejoin: round;
  }
  .second {
    stroke: var(--second-hand);
    stroke-width: 1.2;
    stroke-linecap: butt;
  }
  .cap {
    fill: var(--cap);
  }
  .dim .hands,
  .dim .plate text {
    opacity: 0.5;
  }
</style>
