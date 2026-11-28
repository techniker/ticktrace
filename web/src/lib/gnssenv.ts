// Presentation helpers of the signal environment (gnss-env): the sky map
// geometry and colour bins, and the texts. The wording reports deviations
// from this site's normal, never a cause.
import type { GnssCell, GnssCoverage, GnssEnv, GnssEvent, GnssHint } from './api';
import { SEQUENTIAL, type ThemeName } from './palette';
import type { Tone } from './status';
import { formatDurationS } from './format';
import { systemName } from './deviceapi';

/** The upper limits (dB) of the first four deficit bins; the fifth is open. */
export const DEFICIT_BINS = [2, 4, 7, 10] as const;

/** The bin (0..4) of a C/N0 deficit in dB; deficits at or below 0 are bin 0. */
export function deficitBin(db: number): number {
  const i = DEFICIT_BINS.findIndex((lim) => db < lim);
  return i === -1 ? DEFICIT_BINS.length : i;
}

/** The legend labels of the bins: "< 2", "2–4", ..., "≥ 10". */
export function binLabels(): string[] {
  const out = [`< ${DEFICIT_BINS[0]}`];
  for (let i = 1; i < DEFICIT_BINS.length; i++) out.push(`${DEFICIT_BINS[i - 1]}–${DEFICIT_BINS[i]}`);
  out.push(`≥ ${DEFICIT_BINS[DEFICIT_BINS.length - 1]}`);
  return out;
}

/** The colour of a deficit in the theme's sequential palette. */
export function deficitColour(db: number, theme: ThemeName): string {
  return SEQUENTIAL[theme][deficitBin(db)];
}

const EL_DEG = 5;
const AZ_DEG = 10;

/** The elevation and azimuth range of a cell in degrees. */
export function cellRange(c: Pick<GnssCell, 'el_bin' | 'az_bin'>): { el0: number; el1: number; az0: number; az1: number } {
  return { el0: c.el_bin * EL_DEG, el1: Math.min(90, (c.el_bin + 1) * EL_DEG), az0: c.az_bin * AZ_DEG, az1: (c.az_bin + 1) * AZ_DEG };
}

const pt = (r: number, azDeg: number, cx: number, cy: number) => {
  const a = (azDeg * Math.PI) / 180;
  return [cx + r * Math.sin(a), cy - r * Math.cos(a)].map((v) => Math.round(v * 100) / 100);
};

/**
 * The SVG path of a cell in the skyplot geometry (Skyplot.svelte): north
 * up, east right, the horizon at radius R around (cx, cy), the zenith in
 * the centre. The cell is the ring sector between its elevations and
 * azimuths (clockwise from north).
 */
export function cellPath(c: Pick<GnssCell, 'el_bin' | 'az_bin'>, R: number, cx: number, cy: number): string {
  const { el0, el1, az0, az1 } = cellRange(c);
  const rOut = (R * (90 - el0)) / 90;
  const rIn = (R * (90 - el1)) / 90;
  const [x1, y1] = pt(rOut, az0, cx, cy);
  const [x2, y2] = pt(rOut, az1, cx, cy);
  const r2 = Math.round(rOut * 100) / 100;
  if (rIn <= 0) return `M${cx} ${cy}L${x1} ${y1}A${r2} ${r2} 0 0 1 ${x2} ${y2}Z`;
  const [x3, y3] = pt(rIn, az1, cx, cy);
  const [x4, y4] = pt(rIn, az0, cx, cy);
  const r1 = Math.round(rIn * 100) / 100;
  return `M${x1} ${y1}A${r2} ${r2} 0 0 1 ${x2} ${y2}L${x3} ${y3}A${r1} ${r1} 0 0 0 ${x4} ${y4}Z`;
}

const pct = (v: number) => `${Math.round(v * 100)} %`;
const db = (v: number) => `${Math.abs(v) < 0.05 ? '0' : v.toFixed(1)} dB`;

/** The class of a cell in words. */
export function classText(c: GnssCell['class']): string {
  return c === 'obstruction' ? 'obstruction-like' : c === 'multipath' ? 'multipath-like' : '';
}

/** A cell's values in one line (tooltip, worst cells). */
export function cellText(c: GnssCell): string {
  const { el0, el1, az0, az1 } = cellRange(c);
  const parts = [`elevation ${el0}–${el1}°, azimuth ${az0}–${az1}°`];
  if (c.deficit_db !== null) parts.push(c.deficit_db >= 0 ? `${db(c.deficit_db)} below clear sky` : `${db(-c.deficit_db)} above clear sky`);
  parts.push(`${c.n} observations, ${pct(c.lock_ratio)} locked`);
  if (c.pr_res_rms !== null) parts.push(`residual RMS ${c.pr_res_rms} (raw)`);
  if (c.class) parts.push(classText(c.class));
  if (c.thin) parts.push('too few observations to judge');
  return parts.join(', ');
}

/** The learning state while the baseline is not ready. */
export function learningText(l: GnssEnv['learning']): string {
  const have = l.have_days.toFixed(1);
  return `Learning this site's normal C/N0: needs ${l.need_days} days of data; ${have} ${l.have_days === 1 ? 'day' : 'days'} so far.`;
}

/** Tone of a hint: an indication is a warning, no indication ok. */
export function hintTone(h: GnssHint): Tone {
  return h.status === 'indication' ? 'warn' : h.status === 'no_indication' ? 'ok' : 'none';
}

/** The status of a hint in words. */
export function hintStatusText(h: GnssHint): string {
  return h.status === 'indication' ? 'indication' : h.status === 'no_indication' ? 'no indication' : 'not available';
}

/** Tone of a group's current index: warn at or below the event threshold, ok above the recovery threshold. */
export function indexTone(v: number | null, thresholds: Record<string, number>): Tone {
  if (v === null) return 'none';
  if (v <= (thresholds.open_db ?? -6)) return 'warn';
  return 'ok';
}

/** A signed dB value with a true minus: "−8.2 dB", "+0.4 dB". */
export function signedDB(v: number): string {
  if (Math.abs(v) < 0.05) return '0 dB';
  return `${v < 0 ? '−' : '+'}${Math.abs(v).toFixed(1)} dB`;
}

/** How long an event lasted (or has lasted, to nowMs). */
export function eventDuration(e: GnssEvent, nowMs: number): string {
  const end = e.end_ns !== null ? Number(BigInt(e.end_ns) / 1_000_000n) : nowMs;
  const start = Number(BigInt(e.start_ns) / 1_000_000n);
  const min = Math.max(1, Math.round((end - start) / 60_000));
  if (min < 120) return `${min} min`;
  const h = Math.floor(min / 60);
  return min % 60 === 0 ? `${h} h` : `${h} h ${min % 60} min`;
}

/** Extra facts of an event: locks and satellites used dropping at the same time. */
export function eventFacts(e: GnssEvent): string {
  const f: string[] = [];
  if (e.locks_dropped) f.push('locks dropped at the same time');
  if (e.used_dropped) f.push('fewer satellites used');
  return f.join(', ');
}

/** The coverage of the window in one sentence. */
export function coverageText(c: GnssCoverage): string {
  if (c.observations === 0) return 'No satellite observations in this window.';
  const src =
    c.history_share > 0
      ? `${pct(c.poll_share)} from polls, ${pct(c.history_share)} from the unit's sky history`
      : 'all from polls (no sky history read)';
  const gaps =
    c.gaps === 0
      ? 'no gaps'
      : `${c.gaps} ${c.gaps === 1 ? 'gap' : 'gaps'}, ${formatDurationS(c.gap_s)} in total, longest ${formatDurationS(c.largest_gap_s)}`;
  return `${c.observations.toLocaleString('en')} observation times, ${src}; ${gaps}.`;
}

/** A satellite's name: "GPS 14". */
export function satName(s: { system: string; sv: number }): string {
  return `${systemName(s.system)} ${s.sv}`;
}

/** The repeatability in words. */
export function repeatText(r: { value: number; sats: number } | null): string {
  if (!r) return 'not enough GPS data from two consecutive days';
  const kind = r.value >= 0.5 ? 'repeats with the satellite geometry (fixed reflectors)' : r.value >= 0.2 ? 'partly repeats' : 'does not repeat (random)';
  return `${r.value.toFixed(2)} over ${r.sats} GPS satellites: the C/N0 pattern ${kind}`;
}

/** Labels of the timeline lines. */
export function groupLabel(idx: string): string {
  return idx.toUpperCase();
}
