// The correlation matrix of the Δ series (GET /comparison/matrix): Pearson r
// over time-aligned pairs with the pair count N in every cell. The API sends
// null below 10 pairs or for a constant series; that is shown as "n/a".

import type { Matrix } from '../api';
import { MINUS } from '../format';

export interface MatrixCell {
  /** r at two decimals, or "n/a". */
  r: string;
  n: number;
  /** The id of the column's server. */
  id: number;
}

export interface MatrixRow {
  id: number;
  label: string;
  cells: MatrixCell[];
}

/**
 * The rows of the matrix. In reference mode the reference server(s) are left
 * out: a reference has no Δ of its own (as in the overlay). In ensemble mode
 * every server has a Δ and stays.
 */
export function matrixRows(
  m: Matrix,
  servers: readonly { id: number; label: string; is_reference?: boolean }[],
): MatrixRow[] {
  const info = (id: number) => servers.find((s) => s.id === id);
  const keep = m.servers
    .map((id, i) => ({ id, i }))
    .filter(({ id }) => !(m.mode === 'reference' && info(id)?.is_reference));
  return keep.map(({ id, i }) => ({
    id,
    label: info(id)?.label ?? `server ${id}`,
    cells: keep.map(({ id: cid, i: j }) => {
      const r = m.r[i]?.[j] ?? null;
      return { id: cid, n: m.n[i]?.[j] ?? 0, r: r === null ? 'n/a' : r.toFixed(2).replace('-', MINUS) };
    }),
  }));
}
