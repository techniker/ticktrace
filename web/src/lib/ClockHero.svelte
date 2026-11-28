<script lang="ts">
  // The dashboard hero: UTC readout with its bound, the
  // seconds bargraph, the date line, local time, the "Your device" line and
  // the statement of what the clock shows. Every face shows UTC (main
  // time: UTC); the local line uses the display timezone.
  import { onMount } from 'svelte';
  import BeepToggle from './BeepToggle.svelte';
  import ClockAnalog from './ClockAnalog.svelte';
  import ClockBar from './ClockBar.svelte';
  import ClockDigital from './ClockDigital.svelte';
  import ClockLed from './ClockLed.svelte';
  import { DEVICE_SIGN_NOTE, deviceLine, statementLine, statusLabel } from './clockframe';
  import { useClockFrame } from './clockloop.svelte';
  import Segmented from './ui/Segmented.svelte';
  import { DEFAULT_DASHBOARD, loadDashboard, type DashboardConfig, type Face } from './dashboard';
  import { navigate, setKioskFromDashboard } from '../router.svelte';
  import { browserTimeZone, dateLine, hms, resolveTimeZone, utcParts, zoneInfo, zoneLabel, zonedParts } from './time';

  const LABEL: Record<Face, string> = { digital: 'Digital', analog: 'Analog', led: 'LED' };

  let cfg = $state<DashboardConfig | null>(null);
  let chosen = $state<Face | null>(null);
  onMount(() => {
    let gone = false;
    void loadDashboard().then((c) => {
      if (!gone) cfg = c;
    });
    return () => {
      gone = true;
    };
  });

  const frame = useClockFrame();
  const face = $derived<Face>(chosen ?? cfg?.default_face ?? 'digital');
  const tz = $derived(resolveTimeZone(null, cfg?.display_tz ?? null, browserTimeZone()));

  const scratch = utcParts(0);
  const valid = $derived(Number.isFinite(frame.ms));
  const date = $derived(valid ? dateLine(utcParts(frame.ms, scratch)) : '');
  const local = $derived(
    // No ms here: ms digits appear only next to their ±, on the
    // UTC readout; the sub-second part would be identical anyway.
    valid ? `Local ${hms(zonedParts(frame.ms, tz, scratch), true, false)} ${zoneLabel(zoneInfo(frame.ms, tz))}` : '',
  );
  // Full screen on click: requestFullscreen must run inside the gesture, so it
  // is called before navigating. Without support (iOS Safari) or on refusal
  // the kiosk view still fills the window.
  function showFullScreen() {
    setKioskFromDashboard(true);
    try {
      const p = document.documentElement.requestFullscreen?.();
      if (p) p.catch(() => {});
    } catch {
      // the kiosk view fills the window anyway
    }
    navigate(`/clock/${face}`);
  }
  function onFaceKey(e: KeyboardEvent) {
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      showFullScreen();
    }
  }
  const device = $derived(deviceLine(frame));
</script>

<section class="hero" data-testid="clock" data-face={face} data-state={frame.state} aria-label="Clock">
  <div class="main">
    <div
      class="face-area"
      data-testid="face-area"
      class:round={face !== 'digital'}
      role="button"
      tabindex="0"
      aria-label="Show the clock full screen"
      onclick={showFullScreen}
      onkeydown={onFaceKey}
    >
      {#if face === 'digital'}
        <ClockDigital {frame} tz="UTC" />
      {:else if face === 'analog'}
        <div class="box"><ClockAnalog {frame} tz="UTC" mode={cfg?.analog_mode ?? 'sweep'} /></div>
      {:else}
        <div class="box"><ClockLed {frame} tz="UTC" color={cfg?.led_color ?? 'red'} /></div>
      {/if}
    </div>
    <ClockBar {frame} />
    <div class="row" class:dim={!frame.corrected}>
      <span data-testid="date-line">{date}</span>
      <span class="local" data-testid="local-line">{local}</span>
    </div>
    <p class="statement" data-testid="statement">{statementLine(frame)}</p>
  </div>

  <div class="side">
    {#if cfg && cfg.faces_enabled.length > 1}
      <Segmented
        options={cfg.faces_enabled.map((f) => ({ value: f, label: LABEL[f] }))}
        value={face}
        label="Clock face"
        onchange={(f) => (chosen = f)}
      />
    {/if}
    <p class="status" data-testid="sync-status" class:stale={frame.state === 'stale'}>{statusLabel(frame.state)}</p>
    <BeepToggle beep={cfg?.beep ?? DEFAULT_DASHBOARD.beep} />
    <p class="device" data-testid="device-line" title={DEVICE_SIGN_NOTE} aria-describedby="device-sign-note">
      {device}
    </p>
    <span id="device-sign-note" class="sr-only">{DEVICE_SIGN_NOTE}</span>
  </div>
</section>

<style>
  .hero {
    display: grid;
    grid-template-columns: minmax(0, 1fr) minmax(14rem, 18rem);
    gap: var(--sp-4) var(--sp-6);
    padding-bottom: var(--sp-5);
    border-bottom: 1px solid var(--rule);
  }
  .main {
    display: flex;
    flex-direction: column;
    gap: var(--sp-2);
    min-width: 0;
  }
  .side {
    display: flex;
    flex-direction: column;
    align-items: flex-start;
    gap: var(--sp-3);
    min-width: 0;
    padding-left: var(--sp-5);
    border-left: 1px solid var(--rule);
    font-size: var(--fs-sm);
  }
  .face-area {
    min-width: 0;
    cursor: pointer;
    border-radius: var(--radius-sm);
  }
  .face-area:hover {
    outline: 1px solid var(--rule);
    outline-offset: 0.35rem;
  }
  .face-area:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 0.35rem;
  }
  .box {
    width: min(100%, 22rem);
    margin-inline: auto;
  }
  .status {
    margin: 0;
    color: var(--text-muted);
  }
  .status.stale {
    color: var(--warn);
  }
  .row {
    display: flex;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-6);
  }
  .local {
    font-size: var(--fs-sm);
    color: var(--text-muted);
    align-self: baseline;
  }
  .row.dim {
    color: var(--text-muted);
  }
  p {
    margin: 0;
  }
  .device {
    cursor: help;
  }
  .statement {
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
  @media (max-width: 719.98px) {
    .hero {
      grid-template-columns: minmax(0, 1fr);
    }
    .side {
      flex-direction: row;
      flex-wrap: wrap;
      align-items: center;
      padding-left: 0;
      border-left: 0;
    }
    .side .status,
    .side .device {
      flex-basis: 100%;
    }
    .side .status {
      order: -1;
    }
    .row {
      flex-direction: column;
      font-size: var(--fs-sm);
    }
  }
</style>
