// The cursor tooltip of the time charts: a small uPlot plugin. At the
// cursor it shows the time (UTC) of the nearest data point and, for every
// visible entry (in legend order), a swatch in the series colour, the name
// and the value as the legend formats it; "—" where the series has no value
// there (a gap, or the cursor outside the time span the series covers). It
// also draws a vertical cursor line (no horizontal one) and a point marker
// on each entry's line.
//
// The box sits beside the cursor inside the plot area, on the right unless
// it would run out of the plot there, never under the pointer (it ignores
// pointer events), and hides when the cursor leaves the plot. Where it fits
// on neither side (narrow screens) it drops the names and shows swatch and
// value only; the legend under the plot names the colours. Touch: a tap
// on the plot moves the cursor there (the browser's emulated mouse events),
// a tap elsewhere hides it. Styles come from classes (Chart.svelte) and
// CSSOM properties only: the CSP allows no inline style attributes.

import type uPlot from 'uplot';
import { utcString } from '../format';

/** One row of the tooltip: the first series gives colour and visibility; the values of all are shown. */
export interface TipEntry {
  label: string;
  /** Series indices; values after the first are shown as secondary text with their prefix. */
  parts: { series: number; prefix?: string }[];
}

export interface TipRow {
  label: string;
  colour: string;
  dashed: boolean;
  /** The main value, then secondary values; "—" when there is none. */
  values: string[];
}

export interface SeriesView {
  show: boolean;
  colour: string;
  dashed: boolean;
  /** The formatted value of the series at the cursor, null when it has none there. */
  value: string | null;
}

/** The rows for the visible entries in legend order. */
export function tipRows(entries: readonly TipEntry[], view: (si: number) => SeriesView): TipRow[] {
  const rows: TipRow[] = [];
  for (const e of entries) {
    if (e.parts.length === 0) continue;
    const main = view(e.parts[0].series);
    if (!main.show) continue;
    rows.push({
      label: e.label,
      colour: main.colour,
      dashed: main.dashed,
      values: e.parts.map((p, k) => {
        const v = k === 0 ? main.value : view(p.series).value;
        const text = v === null || v === '' ? '—' : v;
        return p.prefix && text !== '—' ? `${p.prefix} ${text}` : text;
      }),
    });
  }
  return rows;
}

/**
 * Where the box goes (px, relative to the plot area): `gap` right of and
 * below the cursor; left of it when it would leave the plot on the right
 * (if it fits on neither side, on the side with more room, clamped);
 * moved up to stay inside at the bottom; never above or left of the plot
 * (a box larger than the plot starts at its top-left corner).
 */
export function tipPosition(
  cx: number,
  cy: number,
  w: number,
  h: number,
  boxW: number,
  boxH: number,
  gap = 12,
): { left: number; top: number; flipped: boolean } {
  let left = cx + gap;
  let flipped = false;
  // Flip when it fits on the left, or (fitting on neither side) when the
  // left has at least as much room; then clamp into the plot.
  if (left + w > boxW && (cx - gap - w >= 0 || cx >= boxW - cx)) {
    left = cx - gap - w;
    flipped = true;
  }
  left = Math.max(0, Math.min(left, boxW - w));
  let top = cy + gap;
  if (top + h > boxH) top = boxH - h;
  return { left: Math.max(0, left), top: Math.max(0, top), flipped };
}

/** Whether a box of width w fits left or right of the cursor (with the gap) inside the plot. */
export function fitsBeside(cx: number, w: number, boxW: number, gap = 12): boolean {
  return cx + gap + w <= boxW || cx - gap - w >= 0;
}

/** First and last index of a column with a value (null rows count: they are gaps inside the span). */
export function seriesSpan(col: readonly (number | null | undefined)[] | undefined): [number, number] | null {
  if (!col) return null;
  let a = -1;
  let b = -1;
  for (let i = 0; i < col.length; i++) {
    if (typeof col[i] === 'number') {
      if (a < 0) a = i;
      b = i;
    }
  }
  return a < 0 ? null : [a, b];
}

const strokeOf = (u: uPlot, si: number): string => {
  const s = u.series[si];
  const st = typeof s.stroke === 'function' ? s.stroke(u, si) : s.stroke;
  return typeof st === 'string' ? st : '';
};

function el<K extends keyof HTMLElementTagNameMap>(tag: K, cls: string, parent?: Element): HTMLElementTagNameMap[K] {
  const e = document.createElement(tag);
  e.className = cls;
  parent?.appendChild(e);
  return e;
}

/**
 * The plugin. `entries` lists the rows (default: every series but x, one
 * row each, named by its label); `surface` is the chart background (the
 * ring of the point markers).
 */
export function tooltipPlugin(cfg: { entries?: TipEntry[]; surface: string }): uPlot.Plugin {
  let tip: HTMLDivElement | null = null;
  let time: HTMLDivElement;
  let list: HTMLDivElement;
  let spans: ([number, number] | null)[] = [];
  let pointSeries = new Set<number>();

  const entries = (u: uPlot): TipEntry[] =>
    cfg.entries ??
    u.series.slice(1).map((s, i) => ({ label: typeof s.label === 'string' ? s.label : '', parts: [{ series: i + 1 }] }));

  function view(u: uPlot, si: number): SeriesView {
    const s = u.series[si];
    const idx = u.cursor.idxs?.[si] ?? null;
    const x0 = u.cursor.idx;
    const span = spans[si];
    let value: string | null = null;
    if (idx !== null && idx !== undefined && x0 !== null && x0 !== undefined && span) {
      const xs = u.data[0];
      const x = xs[x0];
      const inside = x >= xs[span[0]] && x <= xs[span[1]];
      const v = u.data[si]?.[idx];
      if (inside && typeof v === 'number' && typeof s.value === 'function') value = String(s.value(u, v, si, idx));
    }
    return { show: s.show !== false, colour: strokeOf(u, si), dashed: (s.dash?.length ?? 0) > 0, value };
  }

  function hide() {
    if (tip) tip.hidden = true;
  }

  function render(u: uPlot) {
    if (!tip) return;
    if (spans.length !== u.data.length)
      spans = u.data.map((c, i) => (i === 0 ? null : seriesSpan(c as (number | null | undefined)[])));
    const { left, top, idx } = u.cursor;
    if (left === undefined || top === undefined || left < 0 || idx === null || idx === undefined) return hide();
    const rows = tipRows(entries(u), (si) => view(u, si));
    if (rows.length === 0) return hide();
    time.textContent = utcString(u.data[0][idx] * 1000);
    list.replaceChildren(
      ...rows.map((r) => {
        const row = el('div', 'tt-row');
        const sw = el('span', r.dashed ? 'tt-swatch tt-dashed' : 'tt-swatch', row);
        if (r.dashed) sw.style.borderColor = r.colour;
        else sw.style.backgroundColor = r.colour;
        el('span', 'tt-name', row).textContent = r.label;
        const val = el('span', 'tt-value', row);
        val.textContent = r.values[0];
        for (const extra of r.values.slice(1)) el('span', 'tt-extra', row).textContent = extra;
        return row;
      }),
    );
    tip.hidden = false;
    const w = u.over.clientWidth;
    const h = u.over.clientHeight;
    // Too wide for either side of the cursor (narrow screens): values and
    // swatches only; the legend below the plot names the colours.
    tip.classList.remove('tt-compact');
    if (!fitsBeside(left, tip.offsetWidth, w)) tip.classList.add('tt-compact');
    const p = tipPosition(left, top, tip.offsetWidth, tip.offsetHeight, w, h);
    tip.style.transform = `translate(${Math.round(p.left)}px, ${Math.round(p.top)}px)`;
    tip.classList.toggle('tt-flipped', p.flipped);
  }

  return {
    opts: (_u, opts) => {
      const own = entries({ series: opts.series } as unknown as uPlot);
      pointSeries = new Set(own.map((e) => e.parts[0]?.series).filter((s): s is number => s !== undefined));
      opts.cursor = {
        ...opts.cursor,
        y: false,
        points: {
          ...opts.cursor?.points,
          // Markers on the entries' lines only (not on band edges).
          show: (_u2, si) => {
            if (!pointSeries.has(si)) return null as unknown as HTMLElement;
            const pt = document.createElement('div');
            pt.style.borderWidth = '2px';
            return pt;
          },
          size: 9,
          width: 2,
          fill: (u2, si) => strokeOf(u2, si),
          stroke: () => cfg.surface,
        },
      };
    },
    hooks: {
      init: (u) => {
        tip = el('div', 'tt');
        tip.hidden = true;
        tip.setAttribute('data-testid', 'chart-tooltip');
        tip.setAttribute('aria-hidden', 'true');
        time = el('div', 'tt-time', tip);
        list = el('div', 'tt-rows', tip);
        u.over.appendChild(tip);
        u.over.addEventListener('mouseleave', hide);
      },
      setData: () => {
        spans = [];
      },
      setCursor: (u) => render(u),
      setSeries: (u) => render(u),
      destroy: (u) => {
        u.over.removeEventListener('mouseleave', hide);
        tip?.remove();
        tip = null;
      },
    },
  };
}
