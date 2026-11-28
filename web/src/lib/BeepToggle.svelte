<script lang="ts">
  // Minute beep toggle. Off by default; the AudioContext is
  // created inside the click handler because browsers start audio only in a
  // user gesture. In the kiosk (`prompt`) it reads "Tap to enable beep"
  // until tapped, since ?beep=1 alone cannot start audio. When the context
  // is suspended (resume refused, or the OS took the device) the next click
  // resumes it instead of turning the beep off; a separate "turn off"
  // control stays available meanwhile.
  import { onDestroy } from 'svelte';
  import {
    browserAudioContext,
    createBeeper,
    latencyLabel,
    SUSPENDED_LABEL,
    TOO_HIGH_LABEL,
    type BeepConfig,
    type Compensation,
  } from './beep';
  import { timeSync } from './sync';

  let { beep, prompt = false }: { beep: BeepConfig; prompt?: boolean } = $props();

  let on = $state(false);
  let compensation = $state<Compensation>('none');
  let unsupported = $state(false);
  let suspended = $state(false);
  let tooHigh = $state(false);

  const beeper = createBeeper({
    sync: { read: () => timeSync().read() },
    config: () => beep,
    createContext: browserAudioContext,
    onChange: () => {
      on = beeper.enabled;
      compensation = beeper.compensation;
      unsupported = beeper.unsupported;
      suspended = beeper.suspended;
      tooHigh = beeper.latencyTooHigh;
    },
  });
  onDestroy(() => beeper.disable());

  function toggle() {
    if (beeper.enabled && beeper.suspended) beeper.resume();
    else if (beeper.enabled) beeper.disable();
    else beeper.enable();
  }
</script>

<div class="beep" class:prompt>
  <button type="button" data-testid="beep-toggle" aria-pressed={on} onclick={toggle}>
    {#if prompt && !on}Tap to enable beep{:else}Beep {on ? 'on' : 'off'}{/if}
  </button>
  {#if on && suspended}
    <span class="note warn" data-testid="beep-latency" role="status">{SUSPENDED_LABEL}</span>
    <button type="button" class="off" data-testid="beep-off" onclick={() => beeper.disable()}>turn off</button>
  {:else if on && tooHigh}
    <span class="note warn" data-testid="beep-latency" role="status">{TOO_HIGH_LABEL}</span>
  {:else if on}
    <span class="note" data-testid="beep-latency">{latencyLabel(compensation)}</span>
  {:else if unsupported}
    <span class="note" data-testid="beep-latency">audio not available in this browser</span>
  {/if}
</div>

<style>
  .beep {
    display: flex;
    align-items: center;
    flex-wrap: wrap;
    gap: var(--sp-1) var(--sp-3);
    font-size: var(--fs-sm);
  }
  button {
    display: inline-flex;
    align-items: center;
    min-height: var(--ctl-h);
    padding: 0 var(--sp-3);
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    background: var(--surface);
    color: var(--text-muted);
    font: inherit;
    cursor: pointer;
  }
  button[aria-pressed='true'] {
    color: var(--text);
    background: var(--surface-2);
    box-shadow: inset 0 -2px 0 var(--accent);
  }
  button:focus-visible {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
  .note {
    color: var(--text-muted);
  }
  .note.warn {
    color: var(--warn);
  }
  button.off {
    min-height: var(--ctl-h);
    border: 0;
    padding: 0;
    background: none;
    text-decoration: underline;
    box-shadow: none;
  }
  .prompt {
    justify-content: center;
    opacity: 0.7;
    font-size: var(--fs-xs);
  }
</style>
