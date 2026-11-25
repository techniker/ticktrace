// The /graphs gallery: public graph definitions (GET /api/v1/graphs) and the
// copy-paste <img> snippets that hot-link their PNGs (GET /graph/{slug}.png,
// internal/graphsvc).

import { getJSON } from './api';
import type { RangeKey } from './charts/ranges';

export interface GraphDef {
  slug: string;
  title: string;
  type: string;
  default_range: RangeKey;
  /** Root-relative image path, e.g. /graph/lab-offset.png. */
  url: string;
}

export type GraphTheme = 'dark' | 'light';

export interface GraphParams {
  range: RangeKey;
  w: number;
  h: number;
  theme: GraphTheme;
}

/**
 * Size presets, inside the server's bounds (w 320–2000, h 200–1200 px; out
 * of bounds is a 400, never a silent resize). The first is the default.
 */
export const GRAPH_SIZES: readonly { w: number; h: number }[] = [
  { w: 2000, h: 1200 },
  { w: 1200, h: 600 },
  { w: 800, h: 400 },
  { w: 640, h: 320 },
  { w: 400, h: 200 },
];

export const GRAPH_TYPE_NAME: Record<string, string> = {
  offset: 'Offset θ',
  comparison: 'Comparison Δ',
  req_rate: 'Requests per second',
  refclock_offset: 'Device refclock offset',
  temperature: 'Device temperature',
  satellites: 'Satellites',
  stability: 'Stability (TDEV)',
};

/**
 * The range of a graph's preview and snippet: the range chosen for all graphs,
 * or, while none is chosen (null), the definition's own default range.
 */
export function graphRange(def: GraphDef, chosen: RangeKey | null): RangeKey {
  return chosen ?? def.default_range;
}

export const fetchGraphs = () => getJSON<GraphDef[]>('/api/v1/graphs');

/** The absolute image URL (origin = location.origin). */
export function graphUrl(origin: string, def: GraphDef, p: GraphParams): string {
  const q = new URLSearchParams({ range: p.range, w: String(p.w), h: String(p.h), theme: p.theme });
  return `${origin}${def.url}?${q.toString()}`;
}

function escapeAttr(s: string): string {
  return s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
}

/** The <img> tag to paste into another page. */
export function imgSnippet(origin: string, def: GraphDef, p: GraphParams): string {
  const src = escapeAttr(graphUrl(origin, def, p));
  const alt = escapeAttr(def.title || def.slug);
  return `<img src="${src}" width="${p.w}" height="${p.h}" alt="${alt}">`;
}

/**
 * The preview's own URL: the snippet URL, plus a retry counter after a
 * failed load (the server ignores unknown parameters; the counter only
 * makes the browser fetch again).
 */
export function previewSrc(url: string, retry: number): string {
  return retry > 0 ? `${url}&retry=${retry}` : url;
}

export type PreviewState = 'loading' | 'ok' | 'error';

/** The state of a preview whose current src is src, given the last src that loaded and the last that failed. */
export function previewState(src: string, loaded: string | undefined, failed: string | undefined): PreviewState {
  if (failed === src) return 'error';
  if (loaded === src) return 'ok';
  return 'loading';
}

export type CopyResult = 'copied' | 'selected';

/** What the live region announces after a copy attempt. */
export const COPY_MESSAGE: Record<CopyResult, string> = {
  copied: 'Snippet copied to the clipboard.',
  selected: 'The clipboard is not available here: the snippet is selected, press Ctrl+C (⌘C on a Mac) to copy it.',
};

/** Writes text to the clipboard, or reports that the caller must fall back to selecting it. */
export async function copyText(text: string, clipboard: Pick<Clipboard, 'writeText'> | undefined): Promise<CopyResult> {
  if (!clipboard) return 'selected';
  try {
    await clipboard.writeText(text);
    return 'copied';
  } catch {
    return 'selected';
  }
}
