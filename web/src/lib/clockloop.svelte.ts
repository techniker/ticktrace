// The render loop shared by the hero and the kiosk: once per animation frame
// it takes one TimeSync.read() and one Date.now() and writes them into a
// reactive Frame in place. Everything shown is derived from that frame;
// nothing is accumulated from frame to frame.

import { onMount } from 'svelte';
import { newFrame, updateFrame, type Frame } from './clockframe';
import { timeSync } from './sync';

/** Call during component initialisation. */
export function useClockFrame(): Frame {
  const frame = $state(newFrame());
  onMount(() => {
    const ts = timeSync();
    let id = 0;
    const tick = () => {
      updateFrame(frame, ts.read(), Date.now());
      id = requestAnimationFrame(tick);
    };
    tick();
    return () => cancelAnimationFrame(id);
  });
  return frame;
}
