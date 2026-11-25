// Pure helpers behind ServerCard.

import type { Comparison, Sample, ServerInfo } from './api';
import { formatUncertain, nsToMs, utcString } from './format';

/** Sorted copy, oldest first, by the decimal-string t_ns. */
export function sortByT<T extends { t_ns: string }>(xs: readonly T[]): T[] {
  return [...xs].sort((a, b) => {
    const d = BigInt(a.t_ns) - BigInt(b.t_ns);
    return d < 0n ? -1 : d > 0n ? 1 : 0;
  });
}

export function latestSample(sorted: readonly Sample[]): Sample | null {
  return sorted.length > 0 ? sorted[sorted.length - 1] : null;
}

const FAMILIES: Record<string, string> = {
  gps: 'GPS',
  gnss: 'GNSS',
  pzf: 'PZF',
  longwave: 'long-wave',
  timecode: 'time code',
  ptp: 'PTP',
  mrs: 'MRS',
  oscillator: 'oscillator',
  'distribution/module/other': 'distribution/module/other',
  unclassified: 'unclassified',
};

/** Display name of a refclock family (internal/snmp/meinberg Family). */
export function familyLabel(f: string): string {
  return Object.hasOwn(FAMILIES, f) ? FAMILIES[f] : f;
}

const REASONS: Record<string, string> = {
  reference_unavailable: 'reference unavailable',
  ensemble_too_few: 'too few servers for the ensemble',
  outside_window: 'sample outside the comparison window',
  no_sample: 'no sample',
  unhealthy: 'sample not usable',
  overflow: 'value out of range',
  duplicate_sample: 'more than one sample in the epoch',
};

export interface DeltaLine {
  /** "Δ +170 ± 700 µs", or "Δ — …" when there is no value. */
  text: string;
  /** "vs reference server" etc.; empty when not applicable. */
  mode: string;
  /** Time of the comparison point, for a tooltip. */
  title: string;
}

/** The newest Δ ± u of the comparison mode, with the mode's own label. */
export function latestDelta(server: ServerInfo, cmp: Comparison | null): DeltaLine {
  if (cmp === null) return { text: 'Δ — comparison unavailable', mode: '', title: '' };
  if (cmp.mode === 'reference' && server.is_reference) {
    return { text: 'Δ — this is the reference server', mode: '', title: '' };
  }
  const mode = `vs ${cmp.label}`;
  const pts = sortByT(cmp.points);
  const p = pts.length > 0 ? pts[pts.length - 1] : null;
  if (p === null) return { text: 'Δ — no comparison in the last hour', mode, title: '' };
  const title = utcString(nsToMs(p.t_ns));
  if (p.delta_ns === null || p.u_ns === null) {
    const why = Object.hasOwn(REASONS, p.reason) ? REASONS[p.reason] : p.reason || 'no value';
    return { text: `Δ — ${why}`, mode, title };
  }
  return { text: `Δ ${formatUncertain(p.delta_ns, p.u_ns).text}`, mode, title };
}

/** Tone of a device-reported sync state (refclock or NTP): text always goes with it. */
export function syncTone(state: string | undefined): 'ok' | 'bad' | 'none' {
  if (state === 'synchronized') return 'ok';
  if (state === 'notSynchronized') return 'bad';
  return 'none';
}

/** Whether an alarm description adds anything to its name (not empty, not a repeat). */
export function alarmDescShown(name: string, description: string): boolean {
  const norm = (s: string) => s.trim().replace(/\.$/, '').toLowerCase();
  return description.trim() !== '' && norm(description) !== norm(name);
}
