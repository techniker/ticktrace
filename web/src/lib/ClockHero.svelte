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
  <div class="top" class:round={face !== 'digital'}>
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
    {#if cfg && cfg.faces_enabled.length > 1}
      <div class="switch" role="group" aria-label="Clock face">
        {#each cfg.faces_enabled as f (f)}
          <button type="button" aria-pressed={face === f} onclick={() => (chosen = f)}>{LABEL[f]}</button>
        {/each}
      </div>
    {/if}
  </div>

  <div class="status-row">
    <p class="status" data-testid="sync-status" class:stale={frame.state === 'stale'}>{statusLabel(frame.state)}</p>
    <BeepToggle beep={cfg?.beep ?? DEFAULT_DASHBOARD.beep} />
  </div>

  <ClockBar {frame} />

  <div class="row" class:dim={!frame.corrected}>
    <span data-testid="date-line">{date}</span>
    <span class="local" data-testid="local-line">{local}</span>
  </div>
  <p class="device" data-testid="device-line" title={DEVICE_SIGN_NOTE} aria-describedby="device-sign-note">
    {device}
  </p>
  <span id="device-sign-note" class="sr-only">{DEVICE_SIGN_NOTE}</span>
  <p class="statement" data-testid="statement">{statementLine(frame)}</p>
</section>

<style>
  .hero {
    display: flex;
    flex-direction: column;
    gap: 0.6rem;
    padding-bottom: 1.25rem;
    border-bottom: 1px solid var(--rule);
  }
  .top {
    display: flex;
    justify-content: space-between;
    align-items: flex-start;
    gap: 1rem;
  }
  /* Round faces: the switch gets its own row above so the face is centred on
     the full hero width. */
  .top.round {
    flex-direction: column;
    align-items: stretch;
  }
  .top.round .switch {
    order: -1;
    align-self: flex-end;
  }
  .face-area {
    min-width: 0;
    cursor: pointer;
  }
  .face-area:hover {
    outline: 1px solid var(--rule);
    outline-offset: 0.35rem;
  }
  .face-area.round {
    flex: 1;
  }
  .box {
    width: min(100%, 22rem);
    margin-inline: auto;
  }
  .switch {
    display: flex;
    border: 1px solid var(--rule);
    flex: none;
  }
  .switch button {
    font: inherit;
    color: var(--text-muted);
    background: transparent;
    border: 0;
    padding: 0.3rem 0.75rem;
    cursor: pointer;
  }
  .switch button + button {
    border-left: 1px solid var(--rule);
  }
  .switch button[aria-pressed='true'] {
    color: var(--text);
    background: var(--surface-2);
  }
  .status-row {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
    flex-wrap: wrap;
    gap: 0.25rem 1rem;
  }
  .status {
    margin: 0;
    min-height: 1.5em;
    color: var(--text-muted);
  }
  .status.stale {
    color: var(--warn);
  }
  .row {
    display: flex;
    justify-content: space-between;
    flex-wrap: wrap;
    gap: 0.25rem 2rem;
  }
  .local {
    font-size: 0.85em;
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
  .sr-only {
    position: absolute;
    width: 1px;
    height: 1px;
    overflow: hidden;
    clip-path: inset(50%);
    white-space: nowrap;
  }
  .statement {
    color: var(--text-muted);
  }
  @media (max-width: 719.98px) {
    .top {
      flex-direction: column;
    }
    .face-area {
      width: 100%;
    }
    .top.round .switch {
      order: 0;
      align-self: flex-start;
    }
    .row {
      flex-direction: column;
    }
  }
</style>
