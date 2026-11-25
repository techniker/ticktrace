import { describe, expect, it } from 'vitest';
import { SERIES, TOKENS } from './palette';
import { CVD_MIN_DE00, checkPalette, parseThemeCss } from './palettecheck.ts';
import css from '../theme.css?raw';
import { VISIONS, minPairwise } from './colour.ts';

const real = { series: SERIES, tokens: TOKENS };

describe('checkPalette', () => {
  it('passes the shipped palette and theme.css', () => {
    const r = checkPalette(real, css);
    expect(r.failures).toEqual([]);
    expect(r.ok).toBe(true);
  });

  it('uses the documented ΔE00 threshold', () => {
    expect(CVD_MIN_DE00).toBe(10);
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
