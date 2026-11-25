// Time series helpers for the sparklines and charts. A line is drawn only between
// consecutive measurements; where measurements are missing the line breaks
// (a null point, which uPlot leaves as a gap), so a gap is never bridged.

/**
 * The expected spacing (s) between points: the configured interval or the
 * most frequent spacing in the data, whichever is shorter. The shorter one
 * never hides a gap; after an interval increase it can only show extra ones.
 */
export function cadenceS(xs: readonly number[], intervalS: number): number {
  if (xs.length < 3) return intervalS;
  const counts = new Map<number, number>();
  for (let i = 1; i < xs.length; i++) {
    const d = Math.round(xs[i] - xs[i - 1]);
    if (d > 0) counts.set(d, (counts.get(d) ?? 0) + 1);
  }
  let best = 0;
  let bestN = 0;
  for (const [d, n] of counts) {
    if (n > bestN || (n === bestN && d < best)) {
      best = d;
      bestN = n;
    }
  }
  return best > 0 ? Math.min(intervalS, best) : intervalS;
}

export interface Gapped {
  xs: number[];
  ys: (number | null)[];
  /** Number of breaks inserted. */
  gaps: number;
}

/**
 * Inserts a null point between consecutive points more than 1.5 cadences
 * apart (one missed measurement is enough). xs ascending, in seconds.
 */
export function breakGaps(xs: readonly number[], ys: readonly (number | null)[], cadence: number): Gapped {
  const t = breakGapsCols(xs, [ys], 1.5 * cadence);
  return { xs: t.xs, ys: t.cols[0], gaps: t.gaps };
}

export interface GappedCols {
  xs: number[];
  /** One array per column, each as long as xs. */
  cols: (number | null)[][];
  /** Number of breaks inserted. */
  gaps: number;
}

/**
 * breakGaps for several columns that share xs (a line and the two edges of
 * its band): wherever consecutive points are more than maxStep seconds apart,
 * one row is inserted that is null in every column, so a band breaks exactly
 * where its line does.
 */
export function breakGapsCols(
  xs: readonly number[],
  cols: readonly (readonly (number | null)[])[],
  maxStep: number,
): GappedCols {
  const out: GappedCols = { xs: [], cols: cols.map(() => []), gaps: 0 };
  for (let i = 0; i < xs.length; i++) {
    if (i > 0 && xs[i] - xs[i - 1] > maxStep) {
      out.xs.push((xs[i] + xs[i - 1]) / 2);
      for (const c of out.cols) c.push(null);
      out.gaps++;
    }
    out.xs.push(xs[i]);
    cols.forEach((c, k) => out.cols[k].push(c[i]));
  }
  return out;
}
