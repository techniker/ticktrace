<script lang="ts">
  import type { Frame } from './clockframe';

  let { frame }: { frame: Frame } = $props();

  const SEGS = Array.from({ length: 60 }, (_, i) => i);
  // Seconds of the minute are the same in every zone (whole-minute offsets).
  const sec = $derived(Number.isFinite(frame.ms) ? Math.floor((((frame.ms % 60_000) + 60_000) % 60_000) / 1000) : -1);
  // Sub-second fill only for corrected time; device time is shown in whole seconds.
  const frac = $derived(frame.corrected ? (((frame.ms % 1000) + 1000) % 1000) / 1000 : 0);
</script>

<div class="bar" class:dim={!frame.corrected} data-testid="bargraph">
  <div class="segs" aria-hidden="true">
    {#each SEGS as i (i)}<span class="seg" class:on={i < sec}></span>{/each}
    {#if sec >= 0}<span class="sub" style:grid-column={sec + 1} style:transform="scaleX({frac})"></span>{/if}
  </div>
  <span class="label">{sec >= 0 ? String(sec).padStart(2, '0') : '--'} s</span>
</div>

<style>
  .bar {
    display: flex;
    align-items: center;
    gap: 0.75rem;
  }
  .segs {
    flex: 1;
    display: grid;
    grid-template-columns: repeat(60, 1fr);
    gap: 2px;
    height: 0.9rem;
  }
  .seg,
  .sub {
    grid-row: 1;
    background: var(--rule);
  }
  .seg.on,
  .sub {
    background: var(--text);
  }
  .sub {
    transform-origin: left center;
  }
  .label {
    color: var(--text-muted);
    min-width: 3.5ch;
    text-align: right;
  }
  .dim .segs {
    opacity: 0.5;
  }
</style>
