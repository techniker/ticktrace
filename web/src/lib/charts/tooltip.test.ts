import { describe, expect, it } from 'vitest';
import { fitsBeside, seriesSpan, tipPosition, tipRows, type SeriesView, type TipEntry } from './tooltip';

describe('tipPosition', () => {
  it('sits right of and below the cursor when it fits', () => {
    expect(tipPosition(100, 50, 120, 60, 600, 300)).toEqual({ left: 112, top: 62, flipped: false });
  });

  it('flips to the left of the cursor near the right edge', () => {
    expect(tipPosition(550, 50, 120, 60, 600, 300)).toEqual({ left: 418, top: 62, flipped: true });
  });

  it('moves up to stay inside at the bottom', () => {
    expect(tipPosition(100, 280, 120, 60, 600, 300).top).toBe(240);
  });

  it('never leaves the plot on the left or top, even when larger than the plot', () => {
    expect(tipPosition(150, 10, 250, 400, 300, 200)).toEqual({ left: 0, top: 0, flipped: true });
    // Flipped near the left edge of a narrow plot: clamped to the plot, not negative.
    expect(tipPosition(60, 10, 200, 40, 240, 200).left).toBe(40);
  });
});

describe('tipRows', () => {
  const views: Record<number, SeriesView> = {
    1: { show: true, colour: '#E69F00', dashed: false, value: '+1.2 ± 0.3 ms' },
    4: { show: false, colour: '#56B4E9', dashed: false, value: '+0.4 ± 0.1 ms' },
    7: { show: true, colour: '#009E73', dashed: true, value: null },
    9: { show: true, colour: '#009E73', dashed: true, value: '+1 to +3 ms' },
    10: { show: true, colour: '#F0E442', dashed: false, value: '−2.0 ± 0.5 ms' },
    12: { show: false, colour: '#F0E442', dashed: false, value: '−3 to −1 ms' },
  };
  const view = (si: number) => views[si];

  it('keeps legend order, leaves hidden series out and shows — without a value', () => {
    const entries: TipEntry[] = [
      { label: 'a', parts: [{ series: 1 }] },
      { label: 'b', parts: [{ series: 4 }] },
      { label: 'c', parts: [{ series: 7 }, { series: 9, prefix: 'min–max' }] },
      { label: 'd', parts: [{ series: 10 }, { series: 12, prefix: 'min–max' }] },
    ];
    expect(tipRows(entries, view)).toEqual([
      { label: 'a', colour: '#E69F00', dashed: false, values: ['+1.2 ± 0.3 ms'] },
      { label: 'c', colour: '#009E73', dashed: true, values: ['—', 'min–max +1 to +3 ms'] },
      // The secondary series' own show flag does not matter (band edges are hidden with bands off).
      { label: 'd', colour: '#F0E442', dashed: false, values: ['−2.0 ± 0.5 ms', 'min–max −3 to −1 ms'] },
    ]);
  });

  it('treats an empty formatted value as none', () => {
    const r = tipRows([{ label: 'x', parts: [{ series: 1 }] }], () => ({ ...views[1], value: '' }));
    expect(r[0].values).toEqual(['—']);
  });
});

describe('seriesSpan', () => {
  it('is the first and last index with a number; null rows are inside', () => {
    expect(seriesSpan([undefined, null, 3, undefined, null, 5, undefined])).toEqual([2, 5]);
    expect(seriesSpan([undefined, null])).toBeNull();
    expect(seriesSpan(undefined)).toBeNull();
  });
});

describe('fitsBeside', () => {
  it('is true when the box fits on the right or on the left of the cursor', () => {
    expect(fitsBeside(100, 200, 600)).toBe(true);
    expect(fitsBeside(500, 200, 600)).toBe(true);
    expect(fitsBeside(150, 200, 300)).toBe(false);
  });
});
