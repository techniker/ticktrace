// The palette check behind scripts/check-palette.mjs (run by `npm test`).
//
// Series (WCAG 2.2 SC 1.4.11, "each line in a graph"): every colour at least
// 3:1 against the chart background of its theme, not rounded.
//
// Series distinguishability (CIEDE2000; simulated protanopia, deuteranopia
// and tritanopia after Machado et al. 2009, severity 1, linear RGB): each
// theme has at least SERIES_MIN_COUNT colours; the first CORE_SERIES of them
// stay at least CVD_MIN_DE00 apart under normal vision and every
// simulation; the whole set stays at least NORMAL_MIN_DE00 apart under
// normal vision and at least CVD_FULL_MIN_DE00 under every simulation.
//
// Status: ok / warn / bad are text, so at least 4.5:1 (SC 1.4.3) on every
// surface they can sit on (bg, surface, surface-2), and as swatches at least
// 3:1 (SC 1.4.11). Each must also stay at least CVD_MIN_DE00 (ΔE00) from
// every series colour of its theme, under normal vision and each simulation,
// so that a status mark is never mistaken for a series.
//
// theme.css: the tokens in palette.ts must equal those in theme.css (dark
// :root block, [data-theme='light'] block and the prefers-color-scheme block).
//
// Self-contained apart from colour.ts so that Node can load it directly.

import { VISIONS, ciede2000, contrastRatio, linearToLab, minPairwise, simulateLinear } from './colour.ts';
import type { ThemeName, ThemeTokens } from './palette.ts';

/**
 * Minimum pairwise ΔE00 between series colours, under each vision.
 *
 * ENGINEERING JUDGEMENT, not a sourced standard. No authoritative threshold
 * for categorical distinguishability in ΔE00 was found. The values in use
 * range from ~1 (just-noticeable difference, side by side, large patches)
 * via 5 (flagged as an accessibility risk in a 2026 survey of public-health
 * charts) to 15 (merge threshold in image-guided categorical colour mapping)
 * and 20 (default of an online colour-blind palette generator). Thin chart
 * lines need well above the patch JND; 10 is used, with the legend labels and
 * dash patterns as the second cue.
 */
export const CVD_MIN_DE00 = 10;

/** The colours that keep CVD_MIN_DE00 under every vision (the original six). */
export const CORE_SERIES = 6;

/** Colours per theme, so an overlay of up to this many servers repeats none. */
export const SERIES_MIN_COUNT = 10;

/**
 * Minimum pairwise ΔE00 of the whole series set under normal vision.
 * Engineering judgement as above: 1.5 × CVD_MIN_DE00, so that the ten
 * colours read as clearly different hues or lightness steps as thin lines,
 * not as shades of one colour.
 */
export const NORMAL_MIN_DE00 = 15;

/**
 * Minimum pairwise ΔE00 of the whole series set under each simulated
 * deficiency. Ten colours that pass 3:1 on the chart surface and keep 10
 * from the status colours cannot also keep 10 from each other under all
 * three deficiencies (a grid search over sRGB found at most about 9.5 with
 * the core six fixed); 8 still keeps them apart side by side, and colours
 * 7 to 10 come with the legend labels and the cursor tooltip as second cue.
 */
export const CVD_FULL_MIN_DE00 = 8;
export const SERIES_MIN_CONTRAST = 3;

/**
 * Sequential palette (the sky map): neighbouring steps at least this far
 * apart (ΔE00) under normal vision and every simulation, and the first step
 * this far from the surface. Engineering judgement, as CVD_FULL_MIN_DE00:
 * filled cells are larger than lines, and every cell's value is in its
 * tooltip and the worst cells are listed as text.
 */
export const SEQ_STEP_MIN_DE00 = 8;
/** The strongest sequential step against the surface (SC 1.4.11). */
export const SEQ_LAST_MIN_CONTRAST = 3;
export const TEXT_MIN_CONTRAST = 4.5;
export const SWATCH_MIN_CONTRAST = 3;

export interface PaletteInput {
  series: Record<ThemeName, readonly string[]>;
  tokens: Record<ThemeName, ThemeTokens>;
  /** The sequential palette (sky map), checked when given. */
  sequential?: Record<ThemeName, readonly string[]>;
}

export interface CheckResult {
  ok: boolean;
  failures: string[];
  /** Human-readable tables of every value checked. */
  report: string[];
}

const THEMES: readonly ThemeName[] = ['dark', 'light'];
const STATUS = ['ok', 'warn', 'bad'] as const;
const SURFACES = ['bg', 'surface', 'surface-2'] as const;
const TEXT = ['text', 'text-muted', 'accent'] as const;

type Block = Record<string, string>;

function declarations(body: string): Block {
  const out: Block = {};
  for (const m of body.matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/gi)) out[m[1]] = m[2].trim().toLowerCase();
  return out;
}

/** The custom properties of the three theme blocks of theme.css. */
export function parseThemeCss(css: string): { dark: Block; light: Block; lightSystem: Block } {
  const block = (re: RegExp) => {
    const m = re.exec(css);
    return m ? declarations(m[1]) : {};
  };
  return {
    dark: block(/(?:^|\n):root\s*\{([^}]*)\}/),
    light: block(/:root\[data-theme='light'\]\s*\{([^}]*)\}/),
    lightSystem: block(/@media\s*\(prefers-color-scheme:\s*light\)\s*\{\s*:root:not\(\[data-theme='dark'\]\)\s*\{([^}]*)\}/),
  };
}

const f2 = (x: number) => x.toFixed(2);

export function checkPalette(p: PaletteInput, css?: string): CheckResult {
  const failures: string[] = [];
  const report: string[] = [];

  for (const t of THEMES) {
    const tok = p.tokens[t];
    const bg = tok.surface;
    const series = p.series[t];

    report.push(`${t}: series contrast against the chart background ${bg} (min ${SERIES_MIN_CONTRAST}:1)`);
    for (const c of series) {
      const r = contrastRatio(c, bg);
      report.push(`  ${c}  ${f2(r)}:1`);
      if (r < SERIES_MIN_CONTRAST) failures.push(`${t} series ${c} is ${f2(r)}:1 on ${bg}, below ${SERIES_MIN_CONTRAST}:1`);
    }

    if (series.length < SERIES_MIN_COUNT)
      failures.push(`${t} has ${series.length} series colours, fewer than ${SERIES_MIN_COUNT}`);
    const core = series.slice(0, CORE_SERIES);
    report.push(`${t}: minimum pairwise ΔE00 of the first ${core.length} series (min ${CVD_MIN_DE00})`);
    for (const v of VISIONS) {
      if (core.length < 2) break;
      const m = minPairwise(core, v);
      report.push(`  ${v.padEnd(12)} ${f2(m.de)}  (${m.a} / ${m.b})`);
      if (m.de < CVD_MIN_DE00)
        failures.push(`${t} series ${m.a} and ${m.b} are ΔE00 ${f2(m.de)} apart under ${v}, below ${CVD_MIN_DE00}`);
    }
    report.push(
      `${t}: minimum pairwise ΔE00 of all ${series.length} series (min ${NORMAL_MIN_DE00} normal, ${CVD_FULL_MIN_DE00} simulated)`,
    );
    for (const v of VISIONS) {
      if (series.length <= core.length) break;
      const m = minPairwise(series, v);
      const min = v === 'normal' ? NORMAL_MIN_DE00 : CVD_FULL_MIN_DE00;
      report.push(`  ${v.padEnd(12)} ${f2(m.de)}  (${m.a} / ${m.b})`);
      if (m.de < min) failures.push(`${t} series ${m.a} and ${m.b} are ΔE00 ${f2(m.de)} apart under ${v}, below ${min}`);
    }

    report.push(`${t}: status and text contrast on ${SURFACES.map((s) => tok[s]).join(' / ')}`);
    for (const k of [...STATUS, ...TEXT]) {
      const c = tok[k];
      const ratios = SURFACES.map((s) => contrastRatio(c, tok[s]));
      const min = Math.min(...ratios);
      report.push(`  ${k.padEnd(10)} ${c}  ${ratios.map(f2).join(' / ')}`);
      if (min < TEXT_MIN_CONTRAST)
        failures.push(`${t} ${k} ${c} is ${f2(min)}:1 as text, below ${TEXT_MIN_CONTRAST}:1`);
      if ((STATUS as readonly string[]).includes(k)) {
        if (min < SWATCH_MIN_CONTRAST)
          failures.push(`${t} ${k} ${c} is ${f2(min)}:1 as a swatch, below ${SWATCH_MIN_CONTRAST}:1`);
        let near = { de: Infinity, s: '', v: '' };
        for (const s of series)
          for (const v of VISIONS) {
            const de = minPairwise([c, s], v).de;
            if (de < near.de) near = { de, s, v };
          }
        report.push(`             nearest series ${near.s} under ${near.v}: ΔE00 ${f2(near.de)}`);
        for (const s of series) {
          for (const v of VISIONS) {
            const de = minPairwise([c, s], v).de;
            if (de < CVD_MIN_DE00) {
              failures.push(`${t} ${k} ${c} and series ${s} are ΔE00 ${f2(de)} apart under ${v}, below ${CVD_MIN_DE00}`);
              break;
            }
          }
        }
      }
    }
  }

  if (p.sequential) checkSequential(p.sequential, p.tokens, failures, report);

  if (css !== undefined) {
    const blocks = parseThemeCss(css);
    const want: [string, Block, ThemeTokens][] = [
      [':root (dark)', blocks.dark, p.tokens.dark],
      ["[data-theme='light']", blocks.light, p.tokens.light],
      ['prefers-color-scheme: light', blocks.lightSystem, p.tokens.light],
    ];
    for (const [name, block, tok] of want) {
      for (const [k, v] of Object.entries(tok)) {
        const got = block[`--${k}`];
        if (got !== v.toLowerCase())
          failures.push(`theme.css ${name} --${k} is ${got ?? 'missing'}, palette.ts has ${v}`);
      }
    }
  }

  return { ok: failures.length === 0, failures, report };
}

function checkSequential(
  seq: Record<ThemeName, readonly string[]>,
  tokens: Record<ThemeName, ThemeTokens>,
  failures: string[],
  report: string[],
): void {
  for (const t of THEMES) {
    const c = seq[t];
    const bg = tokens[t].surface;
    if (c.length < 3) {
      failures.push(`${t} sequential palette has ${c.length} steps, fewer than 3`);
      continue;
    }
    report.push(`${t}: sequential palette on ${bg} (steps ΔE00 ≥ ${SEQ_STEP_MIN_DE00}, last ≥ ${SEQ_LAST_MIN_CONTRAST}:1)`);
    const last = contrastRatio(c[c.length - 1], bg);
    report.push(`  last step ${c[c.length - 1]} ${f2(last)}:1`);
    if (last < SEQ_LAST_MIN_CONTRAST)
      failures.push(`${t} sequential ${c[c.length - 1]} is ${f2(last)}:1 on ${bg}, below ${SEQ_LAST_MIN_CONTRAST}:1`);
    for (const v of VISIONS) {
      const labs = c.map((h) => linearToLab(simulateLinear(h, v)));
      const surf = linearToLab(simulateLinear(bg, v));
      const steps = labs.slice(1).map((l, i) => ciede2000(labs[i], l));
      report.push(`  ${v.padEnd(12)} L ${labs.map((l) => l[0].toFixed(1)).join(' ')}  ΔE00 ${steps.map(f2).join(' ')}`);
      const dir = Math.sign(labs[labs.length - 1][0] - labs[0][0]);
      for (let i = 1; i < labs.length; i++) {
        if (Math.sign(labs[i][0] - labs[i - 1][0]) !== dir || dir === 0)
          failures.push(`${t} sequential ${c[i - 1]} → ${c[i]} breaks the lightness order under ${v}`);
        if (steps[i - 1] < SEQ_STEP_MIN_DE00)
          failures.push(`${t} sequential ${c[i - 1]} and ${c[i]} are ΔE00 ${f2(steps[i - 1])} apart under ${v}, below ${SEQ_STEP_MIN_DE00}`);
      }
      const first = ciede2000(surf, labs[0]);
      if (first < SEQ_STEP_MIN_DE00)
        failures.push(`${t} sequential ${c[0]} is ΔE00 ${f2(first)} from the surface under ${v}, below ${SEQ_STEP_MIN_DE00}`);
    }
  }
}
