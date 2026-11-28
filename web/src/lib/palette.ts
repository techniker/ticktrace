// The validated colours of both themes: the categorical series palette and
// the theme tokens the palette check needs (surfaces, text, status). theme.css
// carries the same token values; scripts/check-palette.mjs fails when the two
// disagree, when a series colour is below 3:1 on its chart background, when
// two series come closer than the ΔE00 threshold under simulated colour-vision
// deficiency, or when a status colour is below 4.5:1 as text (3:1 as a
// swatch). This file has no imports so that Node can load it directly.
//
// Colour is never the only cue: every series also has a label in the legend
// or caption, overlay series alternate dash patterns, and status always comes
// with its text and a swatch shape.

export type ThemeName = 'dark' | 'light';

/**
 * Series colours in order of use, ten per theme, so that an overlay of up to
 * ten servers needs no repeated colour.
 * - dark: Okabe & Ito (2008), "Color Universal Design", without black (it
 *   vanishes on the dark surface) and without vermillion #D55E00, which no
 *   red status colour could be kept ΔE00 10 away from under protanopia and
 *   deuteranopia. Hex values as in R's palette.colors("Okabe-Ito").
 * - light: the darker option: the four Okabe–Ito
 *   colours that reach 3:1 on white (blue, vermillion, bluish green, reddish
 *   purple), then Paul Tol's "muted" wine and indigo. Tol "bright" minus its
 *   yellow, cyan and grey was evaluated and rejected: #EE6677 is only 3.09:1
 *   on white and its blue/green pair falls to ΔE00 8.6 under tritanopia.
 * The first six of each theme (CORE_SERIES) are unchanged and keep ΔE00 ≥ 10
 * under every simulated deficiency. Colours 7 to 10 were found by a search
 * over the sRGB grid (step 8) that keeps 3:1 on the chart background and
 * ΔE00 ≥ 10 from every status colour under every vision, and maximises the
 * smallest pairwise ΔE00 of the whole set under normal vision and the three
 * simulations, then picked by eye on both surfaces: dark adds violet, light
 * grey, bronze and plum; light adds violet, cornflower, magenta and olive.
 * Ten colours cannot all stay ΔE00 10 apart under every deficiency; the
 * whole set keeps ΔE00 ≥ 15 under normal vision and ≥ 8 under each
 * simulation (see palettecheck.ts).
 */
export const SERIES: Record<ThemeName, readonly string[]> = {
  dark: ['#E69F00', '#56B4E9', '#009E73', '#F0E442', '#0072B2', '#CC79A7', '#9C7CFF', '#D0D0D0', '#7C6212', '#905080'],
  light: ['#0072B2', '#D55E00', '#009E73', '#CC79A7', '#882255', '#332288', '#5028F8', '#5890F8', '#C800A0', '#709048'],
};

/**
 * Sequential colours of the signal environment's sky map, weakest to
 * strongest C/N0 deficit (five bins), per theme: light runs from pale sand
 * to dark plum on white, dark from dusk violet to pale gold on the dark
 * surface, so the strongest deficit is also the strongest mark in both
 * themes. palettecheck.ts requires lightness to change monotonically under
 * normal vision and every simulated deficiency, neighbouring steps to stay
 * SEQ_STEP_MIN_DE00 apart, the first step to stand out from the surface (an
 * empty cell) and the last to reach 3:1 against it. The cell's value is also
 * in its tooltip and the worst cells are listed as text.
 */
export const SEQUENTIAL: Record<ThemeName, readonly string[]> = {
  light: ['#f4e3c1', '#f1a85f', '#d9572b', '#9c1f3e', '#4f0d4a'],
  dark: ['#3a2d4f', '#7b3a78', '#c4466a', '#f08a4b', '#f9dd8a'],
};

export interface ThemeTokens {
  bg: string;
  surface: string;
  'surface-2': string;
  text: string;
  'text-muted': string;
  accent: string;
  ok: string;
  warn: string;
  bad: string;
}

/** Must equal the custom properties of the same name in theme.css. */
export const TOKENS: Record<ThemeName, ThemeTokens> = {
  dark: {
    bg: '#0e1013',
    surface: '#151820',
    'surface-2': '#1b1f29',
    text: '#e4e7ec',
    'text-muted': '#8c94a3',
    accent: '#5aa9ff',
    ok: '#37e6a0',
    warn: '#a08737',
    bad: '#e65a46',
  },
  light: {
    bg: '#f6f7f9',
    surface: '#ffffff',
    'surface-2': '#eef0f4',
    text: '#15181f',
    'text-muted': '#5a6373',
    accent: '#0b63c4',
    ok: '#006e3c',
    warn: '#735000',
    bad: '#b4321e',
  },
};

/** Charts are drawn on the card surface. */
export const chartBackground = (t: ThemeName): string => TOKENS[t].surface;

/**
 * Dash patterns that accompany the colours in overlays. Overlay series i is
 * drawn in colour i mod n (n = 10 colours per theme) and dash pattern
 * floor(i / n) mod 4 (overlayDash): the first ten series are solid and told
 * apart by colour (dashes do not read on dense data), the next ten repeat the
 * colours dashed, and so on; a colour/dash combination repeats from the 41st
 * series on. The legend label and the cursor tooltip name every series.
 */
export const DASHES: readonly number[][] = [[], [8, 4], [2, 3], [10, 3, 2, 3]];

/** The dash pattern of overlay series i with n colours (see DASHES). */
export const overlayDash = (i: number, n: number): number[] => DASHES[Math.floor(i / n) % DASHES.length];

export interface ChartTheme {
  dark: boolean;
  /** The validated series colours of the current theme. */
  series: readonly string[];
  text: string;
  muted: string;
  rule: string;
  surface: string;
}

/** The theme in force: data-theme if set, else the system preference (dark by default). */
export function currentTheme(): ThemeName {
  const t = document.documentElement.getAttribute('data-theme');
  if (t === 'dark' || t === 'light') return t;
  return window.matchMedia?.('(prefers-color-scheme: light)').matches ? 'light' : 'dark';
}

export function chartTheme(el: Element = document.documentElement): ChartTheme {
  const cs = getComputedStyle(el);
  const name = currentTheme();
  const tok = TOKENS[name];
  const v = (prop: string, fallback: string) => cs.getPropertyValue(prop).trim() || fallback;
  return {
    dark: name === 'dark',
    series: SERIES[name],
    text: v('--text', tok.text),
    muted: v('--text-muted', tok['text-muted']),
    rule: v('--rule', name === 'dark' ? '#2a2f3b' : '#d3d8e0'),
    surface: v('--surface', tok.surface),
  };
}

/** A colour with an alpha (for band fills), from #rrggbb. */
export function withAlpha(hex: string, a: number): string {
  const m = /^#([0-9a-f]{2})([0-9a-f]{2})([0-9a-f]{2})$/i.exec(hex.trim());
  if (!m) return hex;
  const [r, g, b] = m.slice(1).map((x) => parseInt(x, 16));
  return `rgba(${r}, ${g}, ${b}, ${a})`;
}

/**
 * Calls cb when the theme may have changed: the data-theme attribute of the
 * root element or the system colour scheme. Returns the unsubscribe function.
 */
export function onThemeChange(cb: () => void): () => void {
  const mo = new MutationObserver(cb);
  mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] });
  const mq = window.matchMedia?.('(prefers-color-scheme: light)');
  mq?.addEventListener('change', cb);
  return () => {
    mo.disconnect();
    mq?.removeEventListener('change', cb);
  };
}
