import { describe, expect, it } from 'vitest';
import { SEQUENTIAL, SERIES, TOKENS } from './palette';
import {
  CORE_SERIES,
  CVD_FULL_MIN_DE00,
  CVD_MIN_DE00,
  NORMAL_MIN_DE00,
  SERIES_MIN_COUNT,
  checkPalette,
  parseThemeCss,
} from './palettecheck.ts';
import css from '../theme.css?raw';
import { VISIONS, minPairwise } from './colour.ts';

const real = { series: SERIES, tokens: TOKENS, sequential: SEQUENTIAL };

describe('checkPalette', () => {
  it('passes the shipped palette and theme.css', () => {
    const r = checkPalette(real, css);
    expect(r.failures).toEqual([]);
    expect(r.ok).toBe(true);
  });

  it('fails a sequential palette out of lightness order or with too close steps', () => {
    const r = checkPalette({ ...real, sequential: { ...SEQUENTIAL, light: ['#f4e3c1', '#d9572b', '#f1a85f', '#4f0d4a'] } }, css);
    expect(r.failures.join('\n')).toMatch(/light sequential #d9572b → #f1a85f breaks the lightness order under normal/);
    const r2 = checkPalette({ ...real, sequential: { ...SEQUENTIAL, dark: ['#3a2d4f', '#3d2f52', '#c4466a', '#f9dd8a'] } }, css);
    expect(r2.failures.join('\n')).toMatch(/dark sequential #3a2d4f and #3d2f52 are ΔE00 [\d.]+ apart/);
    const r3 = checkPalette({ ...real, sequential: { ...SEQUENTIAL, light: ['#f4e3c1', '#f1a85f', '#f0c0a0'] } }, css);
    expect(r3.failures.join('\n')).toMatch(/light sequential #f0c0a0 is [\d.]+:1/);
  });

  it('uses the documented ΔE00 thresholds', () => {
    expect(CVD_MIN_DE00).toBe(10);
    expect(NORMAL_MIN_DE00).toBe(15);
    expect(CVD_FULL_MIN_DE00).toBe(8);
    expect(CORE_SERIES).toBe(6);
  });

  it('has ten distinct colours per theme and keeps the original six first', () => {
    for (const t of ['dark', 'light'] as const) {
      expect(SERIES[t].length).toBeGreaterThanOrEqual(SERIES_MIN_COUNT);
      expect(new Set(SERIES[t].map((c) => c.toLowerCase())).size).toBe(SERIES[t].length);
    }
    expect(SERIES.dark.slice(0, 6)).toEqual(['#E69F00', '#56B4E9', '#009E73', '#F0E442', '#0072B2', '#CC79A7']);
    expect(SERIES.light.slice(0, 6)).toEqual(['#0072B2', '#D55E00', '#009E73', '#CC79A7', '#882255', '#332288']);
  });

  it('fails a theme with fewer than ten series colours', () => {
    const r = checkPalette({ ...real, series: { ...SERIES, dark: SERIES.dark.slice(0, 6) } }, css);
    expect(r.failures.join('\n')).toMatch(/dark has 6 series colours, fewer than 10/);
  });

  it('fails an added colour too close to another under normal vision', () => {
    // A slightly lighter #CC79A7: passes contrast, but reads as the same pink.
    const dark = [...SERIES.dark.slice(0, 9), '#D486B0'];
    const r = checkPalette({ ...real, series: { ...SERIES, dark } }, css);
    expect(r.ok).toBe(false);
    expect(r.failures.join('\n')).toMatch(/dark series #CC79A7 and #D486B0 are ΔE00 [\d.]+ apart under normal, below 15/);
  });

  it('fails a series colour below 3:1 on the chart background', () => {
    const r = checkPalette({ ...real, series: { ...SERIES, light: [...SERIES.light, '#F0E442'] } }, css);
    expect(r.ok).toBe(false);
    expect(r.failures.join('\n')).toMatch(/light series #F0E442 .*3:1/);
  });

  it('fails series that a colour-blind viewer cannot tell apart', () => {
    // Both pass 3:1 on the dark surface, but collapse under deuteranopia.
    const r = checkPalette({ ...real, series: { ...SERIES, dark: ['#e5604d', '#8f9d2a'] } }, css);
    expect(r.ok).toBe(false);
    expect(r.failures.join('\n')).toMatch(/dark series .*deuteranopia/);
  });

  it('fails status text below 4.5:1 and a status colour reused as a series colour', () => {
    const r1 = checkPalette({ ...real, tokens: { ...TOKENS, light: { ...TOKENS.light, warn: '#c79a2a' } } });
    expect(r1.failures.join('\n')).toMatch(/light warn #c79a2a .*4\.5:1/);
    const r2 = checkPalette({ ...real, tokens: { ...TOKENS, dark: { ...TOKENS.dark, bad: SERIES.dark[5] } } });
    expect(r2.failures.join('\n')).toMatch(/dark bad .*series/);
  });

  it('fails a status colour too close to a series colour (the old dark warn against orange)', () => {
    const r = checkPalette({
      series: { ...SERIES, dark: ['#E69F00', ...SERIES.dark.slice(1)] },
      tokens: { ...TOKENS, dark: { ...TOKENS.dark, warn: '#e0a93b' } },
    });
    expect(r.ok).toBe(false);
    expect(r.failures.join('\n')).toMatch(/dark warn #e0a93b and series #E69F00 are ΔE00 \d/);
  });

  it('keeps every status colour ΔE00 ≥ 10 from every series colour under every vision', () => {
    for (const t of ['dark', 'light'] as const)
      for (const k of ['ok', 'warn', 'bad'] as const)
        for (const s of SERIES[t])
          for (const v of VISIONS) expect(minPairwise([TOKENS[t][k], s], v).de).toBeGreaterThanOrEqual(CVD_MIN_DE00);
  });

  it('fails when theme.css disagrees with palette.ts', () => {
    const drift = css.replace(/--ok: #[0-9a-f]{6};/i, '--ok: #00ff00;');
    const r = checkPalette(real, drift);
    expect(r.ok).toBe(false);
    expect(r.failures.join('\n')).toMatch(/theme\.css .*--ok/);
  });
});

describe('parseThemeCss', () => {
  it('reads the dark, light and system-light blocks', () => {
    const t = parseThemeCss(css);
    expect(t.dark['--surface']).toBe(TOKENS.dark.surface);
    expect(t.light['--surface']).toBe(TOKENS.light.surface);
    expect(t.lightSystem['--surface']).toBe(TOKENS.light.surface);
  });
});
