<script lang="ts">
  import { formatBound, type Frame } from './clockframe';
  import { hms, utcParts, zoneInfo, zoneLabel, zonedParts } from './time';

  let { frame, tz, seconds = true, kiosk = false }: { frame: Frame; tz: string; seconds?: boolean; kiosk?: boolean } =
    $props();

  const scratch = utcParts(0);
  // Milliseconds (and with them the bound) only for corrected time.
  const text = $derived.by(() => {
    if (!Number.isFinite(frame.ms)) return seconds ? '--:--:--' : '--:--';
    return hms(zonedParts(frame.ms, tz, scratch), seconds, frame.corrected);
  });
  const zone = $derived(Number.isFinite(frame.ms) ? zoneLabel(zoneInfo(frame.ms, tz)) : tz);
  const showBound = $derived(frame.corrected && seconds);
</script>

<div class="digital" class:kiosk class:dim={!frame.corrected}>
  <span class="readout" data-testid="readout">{text}</span>
  <span class="meta">
    <span class="zone" data-testid="zone">{zone}</span>
    {#if showBound}<span class="bound" data-testid="bound">±{formatBound(frame.u)}</span>{/if}
  </span>
</div>

<style>
  .digital {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0 1rem;
  }
  .readout {
    font-size: clamp(2.4rem, 9vw, 5.5rem);
    font-weight: 600;
    line-height: 1.05;
    letter-spacing: 0.01em;
    white-space: nowrap;
  }
  .kiosk {
    justify-content: center;
  }
  .kiosk .readout {
    font-size: clamp(3rem, 13vw, 16rem);
  }
  .meta {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    color: var(--text-muted);
    font-size: 1rem;
  }
  .kiosk .meta {
    font-size: clamp(1rem, 2vw, 1.6rem);
  }
  .zone {
    color: var(--text);
  }
  .dim .readout {
    opacity: 0.5;
  }
</style>
