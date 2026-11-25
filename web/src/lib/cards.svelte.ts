// Loads the public servers and each server's card data, and refreshes them
// once per 64 s scheduling epoch. A failed request keeps the last data and
// is reported (error, or the card's failed parts), never shown as "empty".
import { fetchServers, loadCard, type CardData, type ServerInfo } from './api';

export const REFRESH_MS = 64_000;

export class Cards {
  servers = $state.raw<ServerInfo[] | null>(null);
  data = $state.raw<Record<number, CardData>>({});
  /** Set while the server list cannot be fetched; cleared by the next success. */
  error = $state<string | null>(null);
  /** Device time of the last successful refresh of the server list (ms), or null. */
  okAt = $state<number | null>(null);
  /** Device time for relative ages, ticking every 5 s. */
  now = $state(Date.now());

  #running = false;
  #stopped = false;

  /**
   * One refresh. A tick that arrives while a refresh is still running is
   * skipped, so a slow response can never land after (and overwrite) a newer
   * one; nothing is applied after stop.
   */
  async refresh(only?: number): Promise<void> {
    if (this.#running || this.#stopped) return;
    this.#running = true;
    try {
      let all: ServerInfo[];
      try {
        all = await fetchServers();
      } catch (err) {
        console.error('cards: servers unavailable', err);
        if (!this.#stopped) this.error = 'Data could not be refreshed';
        return;
      }
      if (this.#stopped) return;
      const list = only === undefined ? all : all.filter((s) => s.id === only);
      const prev = this.data;
      const loaded = await Promise.all(list.map(async (s) => [s.id, await loadCard(s, prev[s.id] ?? null)] as const));
      if (this.#stopped) return;
      this.servers = all;
      this.data = { ...this.data, ...Object.fromEntries(loaded) };
      this.error = null;
      this.okAt = Date.now();
    } finally {
      this.#running = false;
      if (!this.#stopped) this.now = Date.now();
    }
  }

  /** Starts loading and refreshing; returns the stop function (for onMount). */
  start(only?: number): () => void {
    this.#stopped = false;
    void this.refresh(only);
    const r = setInterval(() => void this.refresh(only), REFRESH_MS);
    const t = setInterval(() => (this.now = Date.now()), 5000);
    return () => {
      this.#stopped = true;
      clearInterval(r);
      clearInterval(t);
    };
  }
}
