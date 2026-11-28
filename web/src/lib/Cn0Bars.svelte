<script lang="ts">
  // C/N0 per satellite, one small bar chart per constellation: bar height
  // is the carrier-to-noise density in dB-Hz (0 to 55), colour as in the
  // skyplot, unlocked satellites hollow. Each bar is labelled with the
  // satellite number and its value.
  import type { SkySat } from './api';
  import { cn0Colour, skyGroups, systemName } from './deviceapi';

  let { satellites }: { satellites: SkySat[] } = $props();

  const groups = $derived(skyGroups(satellites));
  const TOP = 55;
  const H = 60;
  const W = 14;
</script>

<div class="cn0" data-testid="cn0-bars">
  {#each groups as g (g.system)}
    <figure class="group" data-testid="cn0-{g.system.toLowerCase()}">
      <figcaption>{systemName(g.system)} <span class="muted">C/N0 (dB-Hz)</span></figcaption>
      <svg viewBox="0 0 {Math.max(1, g.sats.length) * W + 2} {H + 22}" role="img"
        aria-label="{systemName(g.system)}: C/N0 per satellite">
        <line class="base" x1="0" y1={H} x2={g.sats.length * W + 2} y2={H} />
        {#each g.sats as s, i (s.sv)}
          {@const h = (Math.min(TOP, Math.max(0, s.cn0_dbhz)) / TOP) * H}
          <g data-testid="cn0-bar">
            <rect class="bar" class:unlocked={!s.locked} x={i * W + 3} y={H - h} width={W - 4} height={Math.max(h, 0.5)}
              fill={s.locked ? cn0Colour(s.cn0_dbhz, true) : 'none'} stroke={s.locked ? undefined : cn0Colour(0, false)} />
            <text class="v" x={i * W + 1 + W / 2} y={H - h - 2} text-anchor="middle">{s.cn0_dbhz}</text>
            <text class="sv" x={i * W + 1 + W / 2} y={H + 10} text-anchor="middle">{s.sv}</text>
            <title>{`${systemName(s.system)} ${s.sv}: ${s.cn0_dbhz} dB-Hz${s.locked ? '' : ', not locked'}`}</title>
          </g>
        {/each}
      </svg>
    </figure>
  {/each}
</div>

<style>
  .cn0 {
    display: grid;
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 8rem), 1fr));
    gap: var(--sp-3) var(--sp-4);
    align-items: end;
  }
  .group {
    margin: 0;
    min-width: 0;
  }
  figcaption {
    font-size: var(--fs-xs);
    margin-bottom: var(--sp-1);
  }
  .muted {
    color: var(--text-muted);
  }
  svg {
    display: block;
    width: 100%;
    max-width: 30rem;
    height: auto;
    max-height: 8rem;
    font-family: 'JetBrains Mono', ui-monospace, 'SF Mono', Menlo, Consolas, monospace;
  }
  .base {
    stroke: var(--rule);
  }
  .bar {
    stroke: var(--text);
    stroke-width: 0.4;
  }
  .bar.unlocked {
    stroke-width: 1;
  }
  .v,
  .sv {
    fill: var(--text-muted);
    font-size: 5.5px;
  }
</style>
