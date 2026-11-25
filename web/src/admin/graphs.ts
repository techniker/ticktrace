// Types and form logic of the graph definitions page (internal/admin
// graph_handlers.go), kept apart from the component so it can be tested.
// What a definition may be is the server's to decide; the page only helps
// with what it can see (which servers have SNMP, which is the reference).

import { GRAPH_TYPE_NAME } from '../lib/gallery';
import type { Server } from './manage';

export interface Graph {
  id: number;
  slug: string;
  type: string;
  server_ids: number[];
  default_range: string;
  title: string;
  public: boolean;
  created_at: string;
  /** The path of the public PNG; served only while the graph is public. */
  url: string;
  /** The definition's version; a change or a rename must send back the one it was based on. */
  version: string;
  /** Set by a rename: embeds of the old URL no longer work. */
  warning?: string;
}

export interface GraphList {
  graphs: Graph[];
  types: string[];
  ranges: string[];
}

export interface GraphForm {
  slug: string;
  type: string;
  serverIds: number[];
  range: string;
  title: string;
  public: boolean;
}

/** What a type shows and what servers it takes, for the hint under the type field. */
const TYPE_HINT: Record<string, string> = {
  offset: 'The offset θ of each chosen server as this monitor measures it.',
  comparison: 'Δ of each chosen server against the reference (or the ensemble median). Needs at least one server that is not the reference.',
  req_rate: 'NTP requests per second as the device reports them. Needs servers with SNMP.',
  refclock_offset: 'The offset of the device’s reference clock as the device reports it. Needs servers with SNMP.',
  temperature: 'The device temperature. Needs servers with SNMP.',
  satellites: 'Satellites good and in view. Needs servers with SNMP.',
  stability: 'The time deviation (TDEV) of the offset of exactly one server.',
};

/** The types whose data comes from SNMP polling. */
const SNMP_TYPES: ReadonlySet<string> = new Set(['req_rate', 'refclock_offset', 'temperature', 'satellites']);

export function typeLabel(type: string): string {
  return GRAPH_TYPE_NAME[type] ?? type;
}

export function typeHint(type: string): string {
  return TYPE_HINT[type] ?? 'Choose the servers this graph shows.';
}

/** The form of a stored graph, or of a new one with the server's defaults. */
export function graphForm(g: Graph | null): GraphForm {
  if (!g) return { slug: '', type: 'offset', serverIds: [], range: '24h', title: '', public: false };
  return { slug: g.slug, type: g.type, serverIds: [...g.server_ids], range: g.default_range, title: g.title, public: g.public };
}

/** The body of a create (with the slug) or an update (without: the slug changes by renaming). */
export function graphBody(f: GraphForm, create: boolean): Record<string, unknown> {
  const body: Record<string, unknown> = {
    type: f.type,
    server_ids: [...f.serverIds],
    default_range: f.range,
    title: f.title,
    public: f.public,
  };
  return create ? { slug: f.slug.trim(), ...body } : body;
}

/** Whether a type takes exactly one server (radio buttons) or several (checkboxes). */
export function pickerKind(type: string): 'one' | 'many' {
  return type === 'stability' ? 'one' : 'many';
}

/** ids after ticking or unticking a server; a one-server type keeps only the last one ticked. */
export function selectServer(type: string, ids: readonly number[], id: number, on: boolean): number[] {
  if (!on) return ids.filter((x) => x !== id);
  if (pickerKind(type) === 'one') return [id];
  return ids.includes(id) ? [...ids] : [...ids, id];
}

/** What to say about a server in the picker for this type. */
export function serverTags(type: string, s: Pick<Server, 'reference' | 'snmp'>): string[] {
  const tags: string[] = [];
  if (type === 'comparison' && s.reference) tags.push('reference');
  if (SNMP_TYPES.has(type) && !s.snmp) tags.push('no SNMP');
  return tags;
}

/** The default size of a graph image (internal/graph). */
export const GRAPH_WIDTH = 800;
export const GRAPH_HEIGHT = 400;

/**
 * The admin-only preview of a graph, public or not. The version (and a
 * counter for "try again") only makes the address change when the
 * definition does; the server ignores it.
 */
export function previewPath(g: Pick<Graph, 'slug' | 'version'>, theme: 'dark' | 'light', attempt: number): string {
  const v = attempt > 0 ? `${g.version}-${attempt}` : g.version;
  return `/api/admin/graphs/${g.slug}/preview.png?theme=${theme}&w=${GRAPH_WIDTH}&h=${GRAPH_HEIGHT}&v=${v}`;
}
