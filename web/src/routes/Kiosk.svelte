<script lang="ts">
  // Full-screen single face for wall displays:
  // /clock/{face}?tz=&seconds=&beep=&theme= (see lib/kiosk.ts for the
  // option semantics). All faces show the display timezone here. The screen
  // wake lock is held while visible and the page reloads once a night after
  // 12 h of uptime.
  import { onMount } from 'svelte';
  import BeepToggle from '../lib/BeepToggle.svelte';
  import ClockAnalog from '../lib/ClockAnalog.svelte';
  import ClockDigital from '../lib/ClockDigital.svelte';
  import ClockLed from '../lib/ClockLed.svelte';
  import { statusLabel } from '../lib/clockframe';
  import { useClockFrame } from '../lib/clockloop.svelte';
  import { DEFAULT_DASHBOARD, loadDashboard, type DashboardConfig } from '../lib/dashboard';
  import {
    createNightlyReload,
    createWakeLock,
    parseKioskQuery,
    reloadClock,
    resolveFace,
    type WakeLockLike,
  } from '../lib/kiosk';
  import { isKioskFromDashboard, takeKioskFromDashboard } from '../router.svelte';
  import { timeSync } from '../lib/sync';
  import { applyTheme, effectiveTheme, readChoice } from '../lib/theme';
  import { browserTimeZone, resolveTimeZone } from '../lib/time';

  let { face: requested }: { face: string } = $props();

  const opts = parseKioskQuery(location.search);
  let cfg = $state<DashboardConfig | null>(null);
  let wake = $state('');
  const frame = useClockFrame();

  const face = $derived(cfg ? resolveFace(requested, cfg.faces_enabled, cfg.default_face) : null);
  const tz = $derived(resolveTimeZone(opts.tz, cfg?.display_tz ?? null, browserTimeZone()));
  const wakeNote = $derived(
    wake === 'active' || wake === ''
      ? ''
      : wake === 'insecure'
        ? 'Screen wake lock unavailable (needs HTTPS)'
        : wake === 'unsupported'
          ? 'Screen wake lock not supported by this browser'
          : wake === 'released'
            ? 'Screen wake lock released'
            : `Screen wake lock ${wake}`,
  );

  onMount(() => {
    // ?theme wins over the visitor's stored choice (which main.ts applied).
    const root = document.documentElement;
    applyTheme(root, effectiveTheme(opts.theme, readChoice()));

    // Leaving full screen (Escape, browser control) returns to the dashboard,
    // but only when the kiosk was entered from its click.
    const onFullscreenChange = () => {
      if (!document.fullscreenElement && isKioskFromDashboard()) {
        takeKioskFromDashboard();
        history.back();
      }
    };
    document.addEventListener('fullscreenchange', onFullscreenChange);

    const wl = createWakeLock({
      wakeLock: (navigator as Navigator & { wakeLock?: WakeLockLike }).wakeLock,
      secure: window.isSecureContext,
      doc: document,
      onStatus: (s) => (wake = s),
    });

    let stopReload = () => {};
    let gone = false;
    void loadDashboard().then((c) => {
      if (gone) return;
      cfg = c;
      const now = reloadClock(timeSync());
      stopReload = createNightlyReload({
        startMs: now(),
        tz,
        now,
        timers: window,
        reload: () => location.reload(),
      });
    });

    return () => {
      gone = true;
      document.removeEventListener('fullscreenchange', onFullscreenChange);
      takeKioskFromDashboard();
      wl.stop();
      stopReload();
      applyTheme(root, readChoice());
    };
  });
</script>

<div
  class="kiosk"
  data-testid="kiosk"
  data-face={face}
  data-tz={tz}
  data-seconds={String(opts.seconds)}
  data-beep={String(opts.beep)}
  data-state={frame.state}
>
  <div class="face" class:round={face !== 'digital'}>
    {#if face === 'digital'}
      <ClockDigital {frame} {tz} seconds={opts.seconds} kiosk />
    {:else if face === 'analog'}
      <ClockAnalog {frame} {tz} mode={cfg?.analog_mode ?? 'sweep'} seconds={opts.seconds} />
    {:else if face === 'led'}
      <ClockLed {frame} {tz} color={cfg?.led_color ?? 'red'} seconds={opts.seconds} />
    {/if}
  </div>
  <footer>
    <p class="status" data-testid="sync-status">{statusLabel(frame.state)}</p>
    {#if opts.beep}<BeepToggle beep={cfg?.beep ?? DEFAULT_DASHBOARD.beep} prompt />{/if}
    {#if wakeNote}<p class="wake" data-testid="wakelock">{wakeNote}</p>{/if}
  </footer>
</div>

<style>
  .kiosk {
    min-height: 100vh;
    min-height: 100dvh;
    display: grid;
    grid-template-rows: 1fr auto;
    place-items: center;
    padding: max(1rem, env(safe-area-inset-top)) max(1rem, env(safe-area-inset-right)) max(1rem, env(safe-area-inset-bottom))
      max(1rem, env(safe-area-inset-left));
  }
  .face {
    width: 100%;
  }
  .face.round {
    width: min(92vw, calc(100dvh - 9rem));
  }
  footer {
    text-align: center;
    color: var(--text-muted);
    /* Scales with the face on a wall display. */
    font-size: clamp(0.85rem, 1.4vw, 1.4rem);
  }
  p {
    margin: 0.15rem 0;
  }
  .status {
    min-height: 1.5em;
  }
  .wake {
    opacity: 0.6;
    font-size: 0.75rem;
  }
</style>
