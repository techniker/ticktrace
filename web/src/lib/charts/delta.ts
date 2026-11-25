// Δ (comparison) data of one server for a range, as band groups: one group
// per reference server, since buckets of two references are never merged.

import { getJSON, type Comparison, type ComparisonAgg, type ServerInfo } from '../api';
import { comparisonUrl, sourceFor, windowFor, type RangeKey, type Source } from './ranges';
import { aggTable, rawDeltaTable, splitByRef, type BandGroup } from './transform';

export interface DeltaLoaded {
  range: RangeKey;
  source: Source;
  mode: 'reference' | 'ensemble';
  /** The API's description of the comparison base, shown as is. */
  label: string;
  note?: string;
  groups: BandGroup[];
  xRange: [number, number];
}

function refName(id: number | null, servers: readonly ServerInfo[]): string {
  if (id === null) return 'a non-public reference';
  return servers.find((s) => s.id === id)?.label ?? `server ${id}`;
}

/**
 * The series name of one reference group. In reference mode a group is
 * marked "(vs …)" when the server has groups of several references, or when
 * its reference is not the current one (rows from before the reference
 * changed, e.g. the current reference's own Δ against its predecessor), so
 * no series reads as a Δ against the base it was not compared with.
 */
export function groupName(
  s: ServerInfo,
  ref: number | null,
  mode: DeltaLoaded['mode'],
  groups: number,
  servers: readonly ServerInfo[],
): string {
  if (mode !== 'reference') return s.label;
  const current = servers.find((x) => x.is_reference)?.id ?? null;
  return groups > 1 || ref !== current ? `${s.label} (vs ${refName(ref, servers)})` : s.label;
}

export async function loadDelta(s: ServerInfo, r: RangeKey, servers: readonly ServerInfo[], now = Date.now()): Promise<DeltaLoaded> {
  const src = sourceFor(r);
  const w = windowFor(r, now);
  const url = comparisonUrl(s.id, r, now);
  let mode: DeltaLoaded['mode'];
  let label: string;
  let note: string | undefined;
  const groups: BandGroup[] = [];
  if (src.kind === 'raw') {
    const c = await getJSON<Comparison>(url);
    ({ mode, label, note } = c);
    const parts = splitByRef(c.points);
    for (const [ref, pts] of parts) {
      const name = groupName(s, ref, mode, parts.size, servers);
      groups.push({ label: name, table: rawDeltaTable(pts, s.interval_s), kind: 'raw' });
    }
  } else {
    const c = await getJSON<ComparisonAgg>(url);
    ({ mode, label, note } = c);
    const parts = splitByRef(c.points);
    for (const [ref, pts] of parts) {
      const name = groupName(s, ref, mode, parts.size, servers);
      groups.push({ label: name, table: aggTable(pts, src.bucketS, s.interval_s, 'delta'), kind: 'agg' });
    }
  }
  return { range: r, source: src, mode, label, note, groups, xRange: [w.fromMs / 1000, w.toMs / 1000] };
}

/** "1 min" / "1 h" for an aggregated source. */
export function bucketName(src: Source): string | null {
  return src.kind === 'agg' ? (src.bucket === '1m' ? '1 min' : '1 h') : null;
}
