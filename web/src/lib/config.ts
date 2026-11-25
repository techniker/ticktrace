// The public app configuration (GET /api/v1/config).

export interface AppConfig {
  comparison_mode: 'reference' | 'ensemble';
  /** "disabled" when the instance serves stored data only (TICKTRACE_NO_MONITOR). */
  monitor: 'enabled' | 'disabled';
}

export function sanitizeConfig(raw: unknown): AppConfig | null {
  if (typeof raw !== 'object' || raw === null) return null;
  const r = raw as Record<string, unknown>;
  return {
    comparison_mode: r.comparison_mode === 'ensemble' ? 'ensemble' : 'reference',
    monitor: r.monitor === 'disabled' ? 'disabled' : 'enabled',
  };
}

/** null when the config cannot be loaded (then no claim is made either way). */
export async function loadConfig(): Promise<AppConfig | null> {
  try {
    const res = await fetch('/api/v1/config', { headers: { Accept: 'application/json' } });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    return sanitizeConfig(await res.json());
  } catch (err) {
    console.error('config unavailable', err);
    return null;
  }
}
