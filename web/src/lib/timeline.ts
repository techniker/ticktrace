// The status timeline of the detail page: the state changes of the last
// 7 days as consecutive segments. Before the first known state the segment is
// "unknown" (state null), never filled in.

import type { TimelineEntry } from './api';
import { nsToMs } from './format';

export const WINDOW_MS = 7 * 86_400_000;

/**
 * The API carries the state in force at its window start as an entry at that
 * instant; a first entry this close to the local window start is taken to be
 * that one, so a clock difference between device and server leaves no
 * spurious unknown sliver.
 */
const START_TOLERANCE_MS = 5 * 60_000;

export interface Segment {
  fromMs: number;
  toMs: number;
  state: string | null;
  reason: string;
  /** Share of the window, 0–100. */
  pct: number;
}

export function segments(entries: readonly TimelineEntry[], nowMs: number): Segment[] {
  const start = nowMs - WINDOW_MS;
  // An entry after the device's now (clock difference to the server) is
  // clamped to now, never dropped: the newest state is still shown.
  const pts = entries
    .map((e) => ({ ms: Math.min(nsToMs(e.t_ns), nowMs), state: e.state, reason: e.reason }))
    .sort((a, b) => a.ms - b.ms);
  const out: Omit<Segment, 'pct'>[] = [];
  if (pts.length === 0) {
    out.push({ fromMs: start, toMs: nowMs, state: null, reason: '' });
  } else {
    if (pts[0].ms - start > START_TOLERANCE_MS) {
      out.push({ fromMs: start, toMs: pts[0].ms, state: null, reason: '' });
    }
    pts.forEach((p, i) => {
      const from = Math.max(p.ms, start);
      const to = i + 1 < pts.length ? pts[i + 1].ms : nowMs;
      if (to > from || i === pts.length - 1) out.push({ fromMs: from, toMs: Math.max(to, from), state: p.state, reason: p.reason });
    });
  }
  return out.map((s) => ({ ...s, pct: ((s.toMs - s.fromMs) / WINDOW_MS) * 100 }));
}

export interface Row {
  ms: number;
  state: string;
  reason: string;
  /**
   * True for the API's synthetic first entry: the state already in force
   * when the window opens, not a change at that instant.
   */
  opening: boolean;
}

/** The list under the bar: state changes, oldest first. */
export function rows(entries: readonly TimelineEntry[], nowMs: number): Row[] {
  const start = nowMs - WINDOW_MS;
  return entries
    .map((e) => ({ ms: nsToMs(e.t_ns), state: e.state, reason: e.reason }))
    .sort((a, b) => a.ms - b.ms)
    .map((e, i) => ({ ...e, opening: i === 0 && Math.abs(e.ms - start) <= START_TOLERANCE_MS }));
}
