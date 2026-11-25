// Loads one chart's data. Only the newest request may land: a response that
// arrives after a newer request was started (range or server changed) or
// after cancel() is dropped. A failed refresh keeps the last value and sets
// `error`, so the chart can say it is not current instead of going blank.

import type { RangeKey } from './ranges';
import { sourceFor } from './ranges';

export class Loader<T> {
  value = $state.raw<T | null>(null);
  error = $state<string | null>(null);
  loading = $state(false);
  #gen = 0;

  async run(fn: () => Promise<T>): Promise<void> {
    const g = ++this.#gen;
    this.loading = true;
    try {
      const v = await fn();
      if (g !== this.#gen) return;
      this.value = v;
      this.error = null;
    } catch (err) {
      if (g !== this.#gen) return;
      console.error('chart: data unavailable', err);
      this.error = this.value === null ? 'Data unavailable.' : 'Could not be refreshed; showing the last data loaded.';
    } finally {
      if (g === this.#gen) this.loading = false;
    }
  }

  /** Drops any request in flight. */
  cancel(): void {
    this.#gen++;
    this.loading = false;
  }
}

/** Refresh period: once per 64 s epoch for raw ranges, every 5 min for aggregated ones. */
export function refreshMs(r: RangeKey): number {
  return sourceFor(r).kind === 'raw' ? 64_000 : 300_000;
}
