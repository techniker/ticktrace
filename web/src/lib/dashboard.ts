// The public dashboard configuration (GET /api/v1/dashboard), checked field
// by field so that a malformed or failed response falls back to the
// documented defaults (internal/dashcfg) instead of breaking the page.

export type Face = 'digital' | 'analog' | 'led';
export const FACES: readonly Face[] = ['digital', 'analog', 'led'];
export type AnalogMode = 'sweep' | 'step';
export type LedColor = 'red' | 'amber' | 'green';

export interface DashboardLink {
  title: string;
  url: string;
}

export interface DashboardConfig {
  site_title: string;
  faces_enabled: Face[];
  default_face: Face;
  analog_mode: AnalogMode;
  led_color: LedColor;
  beep: { short_hz: number; short_ms: number; long_hz: number; long_ms: number };
  display_tz: string | null;
  links: DashboardLink[];
  /** HTML rendered on the server from the admin's Markdown (raw HTML dropped there). */
  texts: { html: string }[];
}

export const DEFAULT_DASHBOARD: DashboardConfig = {
  site_title: 'TickTrace',
  faces_enabled: ['digital', 'analog', 'led'],
  default_face: 'digital',
  analog_mode: 'sweep',
  led_color: 'red',
  beep: { short_hz: 1000, short_ms: 100, long_hz: 1000, long_ms: 500 },
  display_tz: null,
  links: [],
  texts: [],
};

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null;

/** Links with a title and an http(s) URL; anything else is dropped. */
function sanitizeLinks(v: unknown): DashboardLink[] {
  if (!Array.isArray(v)) return [];
  return v.flatMap((l) =>
    isObj(l) && typeof l.title === 'string' && l.title !== '' && typeof l.url === 'string' && /^https?:\/\//i.test(l.url)
      ? [{ title: l.title, url: l.url }]
      : [],
  );
}

function sanitizeTexts(v: unknown): { html: string }[] {
  if (!Array.isArray(v)) return [];
  return v.flatMap((t) => (isObj(t) && typeof t.html === 'string' && t.html !== '' ? [{ html: t.html }] : []));
}

const isFace = (v: unknown): v is Face => typeof v === 'string' && (FACES as readonly string[]).includes(v);
const num = (v: unknown, d: number) => (typeof v === 'number' && Number.isFinite(v) ? v : d);

export function sanitizeDashboard(raw: unknown): DashboardConfig {
  const d = DEFAULT_DASHBOARD;
  if (typeof raw !== 'object' || raw === null) return { ...d, links: [], texts: [] };
  const r = raw as Record<string, unknown>;
  const faces = Array.isArray(r.faces_enabled) ? FACES.filter((f) => (r.faces_enabled as unknown[]).includes(f)) : [];
  const enabled = faces.length > 0 ? faces : [...d.faces_enabled];
  const dflt = isFace(r.default_face) && enabled.includes(r.default_face) ? r.default_face : enabled[0];
  const b = (typeof r.beep === 'object' && r.beep !== null ? r.beep : {}) as Record<string, unknown>;
  return {
    site_title: typeof r.site_title === 'string' && r.site_title !== '' ? r.site_title : d.site_title,
    faces_enabled: enabled,
    default_face: dflt,
    analog_mode: r.analog_mode === 'step' ? 'step' : 'sweep',
    led_color: r.led_color === 'amber' || r.led_color === 'green' ? r.led_color : 'red',
    beep: {
      short_hz: num(b.short_hz, d.beep.short_hz),
      short_ms: num(b.short_ms, d.beep.short_ms),
      long_hz: num(b.long_hz, d.beep.long_hz),
      long_ms: num(b.long_ms, d.beep.long_ms),
    },
    display_tz: typeof r.display_tz === 'string' && r.display_tz !== '' ? r.display_tz : null,
    links: sanitizeLinks(r.links),
    texts: sanitizeTexts(r.texts),
  };
}

let cached: Promise<DashboardConfig> | null = null;

/**
 * Fetched once per page load; on failure the defaults apply (and it is
 * logged).
 */
export function loadDashboard(): Promise<DashboardConfig> {
  cached ??= fetch('/api/v1/dashboard', { headers: { Accept: 'application/json' } })
    .then((res) => {
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      return res.json();
    })
    .then(sanitizeDashboard)
    .catch((err) => {
      console.error('dashboard: config unavailable, using defaults', err);
      return sanitizeDashboard(null);
    });
  return cached;
}
