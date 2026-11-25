// The palette check behind scripts/check-palette.mjs (run by `npm test`).
//
// Series (WCAG 2.2 SC 1.4.11, "each line in a graph"): every colour at least
// 3:1 against the chart background of its theme, not rounded.
//
// Series distinguishability: the minimum pairwise CIEDE2000 between the
// series of a theme, under normal vision and simulated protanopia,
// deuteranopia and tritanopia (Machado et al. 2009, severity 1, linear RGB),
// must be at least CVD_MIN_DE00.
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

import { VISIONS, contrastRatio, minPairwise } from './colour.ts';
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
export const SERIES_MIN_CONTRAST = 3;
export const TEXT_MIN_CONTRAST = 4.5;
export const SWATCH_MIN_CONTRAST = 3;

export interface PaletteInput {
  series: Record<ThemeName, readonly string[]>;
  tokens: Record<ThemeName, ThemeTokens>;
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

    report.push(`${t}: minimum pairwise ΔE00 of the series (min ${CVD_MIN_DE00})`);
    for (const v of VISIONS) {
      if (series.length < 2) break;
      const m = minPairwise(series, v);
      report.push(`  ${v.padEnd(12)} ${f2(m.de)}  (${m.a} / ${m.b})`);
      if (m.de < CVD_MIN_DE00)
        failures.push(`${t} series ${m.a} and ${m.b} are ΔE00 ${f2(m.de)} apart under ${v}, below ${CVD_MIN_DE00}`);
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
