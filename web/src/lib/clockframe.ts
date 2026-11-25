// One frame of clock data, computed from a single TimeSync.read() and one
// Date.now(), and the honest formatting of its bounds.
//
// Rounding is never allowed to shrink a bound:
// - the main readout shows the corrected time rounded to the nearest ms, so
//   its bound is the read() bound + 0.5 ms;
// - Date.now() is truncated to whole ms, so the device reading is taken at
//   its centre (+0.5 ms) and the device offset bound gets + 0.5 ms; the
//   offset is then shown to 0.1 ms, which adds another 0.05 ms;
// - a bound is always printed rounded up to the shown resolution (up to a
//   1e-9 floating-point noise allowance, see ROUND_EPS).

import type { Reading, SyncState } from './timesync';

export interface Frame {
  state: SyncState;
  /** true in `synced` and `stale`: ms is the corrected server time */
  corrected: boolean;
  /** Unix ms to display: corrected time rounded to the ms, else Date.now() (device time) */
  ms: number;
  /** bound of the main readout in ms (NaN when not corrected) */
  u: number;
  /** Date.now() − corrected time in ms, positive = device ahead (NaN when not corrected) */
  deviceOffset: number;
  /** bound of deviceOffset as displayed */
  deviceU: number;
}

export function newFrame(): Frame {
  return {
    state: 'syncing',
    corrected: false,
    ms: NaN,
    u: NaN,
    deviceOffset: NaN,
    deviceU: NaN,
  };
}

/** Updates f in place (no allocation). */
export function updateFrame(f: Frame, r: Reading, deviceNow: number): void {
  f.state = r.state;
  f.corrected = (r.state === 'synced' || r.state === 'stale') && Number.isFinite(r.nowMs);
  if (f.corrected) {
    f.ms = Math.round(r.nowMs);
    f.u = r.uncertaintyMs + 0.5;
    f.deviceOffset = deviceNow + 0.5 - r.nowMs;
    f.deviceU = r.uncertaintyMs + 0.5 + 0.05;
  } else {
    f.ms = deviceNow;
    f.u = NaN;
    f.deviceOffset = NaN;
    f.deviceU = NaN;
  }
}

/**
 * Floating-point noise allowance for the round-up: sums of the bound's terms
 * such as 0.1 + 0.2 + 0.4 give 0.7000000000000001, which must show as 0.7,
 * not 0.8. 1e-9 (of a tenth or of a ms) is far below any physical meaning.
 */
const ROUND_EPS = 1e-9;

/** Rounds up to 0.1 ms below 100 ms and to 1 ms above: "3.1 ms", "124 ms". */
export function formatBound(u: number): string {
  if (!Number.isFinite(u)) return '—';
  const tenths = Math.ceil(u * 10 - ROUND_EPS);
  if (tenths < 1000) return `${(tenths / 10).toFixed(1)} ms`;
  return `${Math.ceil(u - ROUND_EPS)} ms`;
}

/** Signed with a true minus, 0.1 ms resolution: "+12.4 ms", "−12.4 ms". */
export function formatOffset(x: number): string {
  const s = Math.abs(x).toFixed(1);
  return `${x < 0 && s !== '0.0' ? '−' : '+'}${s} ms`;
}

export const DEVICE_SIGN_NOTE =
  'Offset = your device clock (Date.now()) minus the corrected time; positive means your device is ahead.';

/** The device line: the signed offset and its bound (the sign says ahead or behind; see DEVICE_SIGN_NOTE). */
export function deviceLine(f: Frame): string {
  if (!f.corrected || !Number.isFinite(f.deviceOffset)) return 'Your device: offset —';
  return `Your device: offset ${formatOffset(f.deviceOffset)} ± ${formatBound(f.deviceU)}`;
}

export function statementLine(f: Frame): string {
  const bound = f.corrected ? `±${formatBound(f.u)}` : '± not yet measured';
  return `Clock shows the monitor host's time, corrected for your network link (${bound})`;
}

export function statusLabel(state: SyncState): string {
  switch (state) {
    case 'syncing':
      return 'synchronising… · device time, not yet corrected';
    case 'resync':
      return 're-synchronising… · device time, not yet corrected';
    case 'stale':
      return 'stale · no successful synchronisation for over 2 min; the bound keeps growing';
    default:
      return '';
  }
}
