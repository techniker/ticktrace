import { describe, expect, it } from 'vitest';
import { matrixRows } from './matrix';

describe('correlation matrix', () => {
  it('shows r with N in every cell and n/a where r is null', () => {
    const rows = matrixRows(
      { mode: 'reference', servers: [1, 2], r: [[1, null], [null, null]], n: [[43, 3], [3, 0]] },
      [
        { id: 1, label: 'A' },
        { id: 2, label: 'B' },
      ],
    );
    expect(rows.map((r) => r.label)).toEqual(['A', 'B']);
    expect(rows[0].cells[0]).toMatchObject({ r: '1.00', n: 43 });
    expect(rows[0].cells[1]).toMatchObject({ r: 'n/a', n: 3 });
    expect(rows[1].cells[1]).toMatchObject({ r: 'n/a', n: 0 });
  });

  it('uses the minus sign and two decimals', () => {
    const rows = matrixRows({ mode: 'ensemble', servers: [1], r: [[-0.456]], n: [[50]] }, [{ id: 1, label: 'A' }]);
    expect(rows[0].cells[0].r).toBe('−0.46');
  });

  it('leaves the reference out in reference mode and keeps every server in ensemble mode', () => {
    const servers = [
      { id: 1, label: 'A', is_reference: false },
      { id: 2, label: 'R', is_reference: true },
      { id: 3, label: 'C', is_reference: false },
    ];
    const m = {
      servers: [1, 2, 3],
      r: [[1, null, 0.5], [null, null, null], [0.5, null, 1]],
      n: [[40, 0, 30], [0, 0, 0], [30, 0, 35]],
    };
    const ref = matrixRows({ mode: 'reference', ...m }, servers);
    expect(ref.map((r) => r.id)).toEqual([1, 3]);
    expect(ref[0].cells.map((c) => c.id)).toEqual([1, 3]);
    expect(ref[0].cells[1]).toMatchObject({ r: '0.50', n: 30 });
    expect(matrixRows({ mode: 'ensemble', ...m }, servers).map((r) => r.id)).toEqual([1, 2, 3]);
  });

  it('labels a server the list does not know by its id', () => {
    const rows = matrixRows({ mode: 'reference', servers: [9], r: [[null]], n: [[0]] }, []);
    expect(rows[0].label).toBe('server 9');
  });
});
