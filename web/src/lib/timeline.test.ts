import { describe, expect, it } from 'vitest';
import { WINDOW_MS, rows, segments } from './timeline';

const NOW = Date.UTC(2026, 10, 24, 12);
const ns = (ms: number) => (BigInt(ms) * 1_000_000n).toString();
const e = (ms: number, state: string, reason = '') => ({ t_ns: ns(ms), state, reason });

describe('status timeline', () => {
  it('unknown before the first known state, then each state until the next', () => {
    const s = segments([e(NOW - 86_400_000, 'synchronized'), e(NOW - 7_200_000, 'outside_limit', 'δ above limit')], NOW);
    expect(s.map((x) => x.state)).toEqual([null, 'synchronized', 'outside_limit']);
    expect(s[2].reason).toBe('δ above limit');
    expect(s[0].fromMs).toBe(NOW - WINDOW_MS);
    expect(s[2].toMs).toBe(NOW);
    expect(s.reduce((a, x) => a + x.pct, 0)).toBeCloseTo(100, 6);
  });

  it('an entry at the window start (state in force then) leaves no unknown segment', () => {
    const s = segments([e(NOW - WINDOW_MS + 1000, 'unreachable'), e(NOW - 1000, 'synchronized')], NOW);
    expect(s.map((x) => x.state)).toEqual(['unreachable', 'synchronized']);
  });

  it('no entries: the whole window is unknown', () => {
    expect(segments([], NOW)).toEqual([{ fromMs: NOW - WINDOW_MS, toMs: NOW, state: null, reason: '', pct: 100 }]);
  });

  it('an event after the device clock is clamped to now, not dropped', () => {
    const s = segments([e(NOW - 3_600_000, 'synchronized'), e(NOW + 30_000, 'unreachable')], NOW);
    expect(s[s.length - 1].state).toBe('unreachable');
    expect(s[s.length - 1].toMs).toBe(NOW);
  });

  it('the synthetic opening entry is marked as in force at window start', () => {
    const r = rows([e(NOW - 2000, 'synchronized'), e(NOW - WINDOW_MS + 500, 'unreachable', 'timeout')], NOW);
    expect(r.map((x) => [x.state, x.opening])).toEqual([
      ['unreachable', true],
      ['synchronized', false],
    ]);
    expect(rows([e(NOW - 86_400_000, 'synchronized')], NOW)[0].opening).toBe(false);
  });
});
