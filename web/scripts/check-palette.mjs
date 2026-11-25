// Palette check, run by `npm test`: WCAG contrast of every series colour
// against its theme's chart background (3:1), minimum pairwise CIEDE2000 of
// the series under normal vision and simulated protanopia, deuteranopia and
// tritanopia (Machado et al. 2009), status colours as text (4.5:1) and as
// swatches (3:1), and theme.css agreeing with palette.ts. The threshold and
// its basis are documented in src/lib/palettecheck.ts (CVD_MIN_DE00: 10,
// engineering judgement). Exits non-zero on any failure.
//
// Node loads the TypeScript sources directly (type stripping, Node >= 22.18).

import { readFileSync } from 'node:fs';
import { SERIES, TOKENS } from '../src/lib/palette.ts';
import { checkPalette } from '../src/lib/palettecheck.ts';

const css = readFileSync(new URL('../src/theme.css', import.meta.url), 'utf8');
const r = checkPalette({ series: SERIES, tokens: TOKENS }, css);
if (process.argv.includes('--report') || !r.ok) console.log(r.report.join('\n'));
if (!r.ok) {
  console.error('\npalette check FAILED:\n  ' + r.failures.join('\n  '));
  process.exit(1);
}
console.log('palette check passed (series contrast, CVD ΔE00, status contrast, theme.css in sync)');
