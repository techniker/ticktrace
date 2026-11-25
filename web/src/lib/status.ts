// Status labels and colours. The colour is never shown without
// its text label. Unknown states are shown verbatim and uncoloured.

export type Tone = 'ok' | 'warn' | 'bad' | 'none';

const LABELS: Record<string, string> = {
  refused: 'refused',
  unreachable: 'unreachable',
  unsynchronized: 'unsynchronized',
  rate_limited: 'rate-limited',
  refclock_degraded: 'refclock degraded',
  // The operator's declared policy, not a measured protocol fault.
  outside_limit: 'outside operator limit (policy)',
  synchronized: 'synchronized',
  disabled: 'disabled',
};

const TONES: Record<string, Tone> = {
  refused: 'bad',
  unreachable: 'bad',
  unsynchronized: 'bad',
  rate_limited: 'warn',
  refclock_degraded: 'warn',
  outside_limit: 'warn',
  synchronized: 'ok',
};

/** The text label of a state; null (no evaluation yet) reads "no status yet". */
export function statusLabel(state: string | null): string {
  if (state === null) return 'no status yet';
  return Object.hasOwn(LABELS, state) ? LABELS[state] : state;
}

export function statusTone(state: string | null): Tone {
  return state !== null && Object.hasOwn(TONES, state) ? TONES[state] : 'none';
}

export type Shape = 'circle' | 'triangle' | 'diamond' | 'square';
const SHAPES: Record<Tone, Shape> = { ok: 'circle', warn: 'triangle', bad: 'diamond', none: 'square' };

/** The swatch shape of a tone, so that status is not told by colour alone. */
export function toneShape(tone: Tone): Shape {
  return SHAPES[tone];
}

/** The quantity a "within uncertainty of limit" entry refers to. */
export function limitName(limit: string, basis: string): string {
  if (limit === 'offset') return '|θ|';
  if (limit === 'delta') {
    if (basis === 'delta_ensemble') return '|Δ| vs ensemble median';
    if (basis === 'delta_reference') return '|Δ| vs reference server';
    return '|Δ|';
  }
  return limit;
}
