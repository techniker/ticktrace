import { describe, expect, it } from 'vitest';
import { breakGaps, cadenceS } from './series';

describe('gaps stay gaps', () => {
  it('inserts a null between samples further apart than 1.5 cadences', () => {
    const xs = [0, 64, 128, 768, 832];
    const ys = [1, 2, 3, 4, 5];
    const r = breakGaps(xs, ys, 64);
    expect(r.gaps).toBe(1);
    expect(r.xs).toEqual([0, 64, 128, 448, 768, 832]);
    expect(r.ys).toEqual([1, 2, 3, null, 4, 5]);
  });

  it('a single missed cycle is a gap', () => {
    expect(breakGaps([0, 64, 192], [1, 2, 3], 64).gaps).toBe(1);
  });

  it('regular data has no gaps', () => {
    const r = breakGaps([0, 64, 128, 192], [1, 2, 3, 4], 64);
    expect(r.gaps).toBe(0);
    expect(r.ys).toEqual([1, 2, 3, 4]);
  });

  it('cadence is the configured interval or the most frequent spacing, whichever is shorter', () => {
    expect(cadenceS([0, 64, 128, 192, 1000], 1024)).toBe(64);
    expect(cadenceS([0, 128, 256, 384], 64)).toBe(64);
    expect(cadenceS([0], 64)).toBe(64);
  });
});
