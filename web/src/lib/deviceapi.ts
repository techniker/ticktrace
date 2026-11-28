// Presentation helpers of the meinbergOS REST API data (device-api): the
// constellation names and order, the antenna and clock tones, the skyplot
// geometry and the C/N0 colour scale.
import type { ApiSnapshot, DeviceApi, SatSystem, SkySat } from './api';
import type { Tone } from './status';

/** Display order and names of the constellations; others follow alphabetically. */
const SYSTEMS: Record<string, { name: string; letter: string; order: number }> = {
  GPS: { name: 'GPS', letter: 'G', order: 0 },
  GLONASS: { name: 'GLONASS', letter: 'R', order: 1 },
  GALILEO: { name: 'Galileo', letter: 'E', order: 2 },
  BEIDOU: { name: 'BeiDou', letter: 'C', order: 3 },
  QZSS: { name: 'QZSS', letter: 'J', order: 4 },
  SBAS: { name: 'SBAS', letter: 'S', order: 5 },
  WAAS: { name: 'WAAS', letter: 'S', order: 6 },
  EGNOS: { name: 'EGNOS', letter: 'S', order: 7 },
};

/** The usual name of a constellation (GALILEO → Galileo). */
export function systemName(type: string): string {
  return SYSTEMS[type.toUpperCase()]?.name ?? type;
}

/** The RINEX letter of a constellation (G, R, E, C, ...), '?' when unknown. */
export function systemLetter(type: string): string {
  return SYSTEMS[type.toUpperCase()]?.letter ?? '?';
}

function systemOrder(type: string): number {
  return SYSTEMS[type.toUpperCase()]?.order ?? 100;
}

/** Sorts constellations GPS, GLONASS, Galileo, BeiDou, then the rest by name. */
export function bySystem<T>(items: readonly T[], type: (t: T) => string): T[] {
  return [...items].sort((a, b) => systemOrder(type(a)) - systemOrder(type(b)) || type(a).localeCompare(type(b)));
}

/** The constellations of the snapshot in display order (empty without satellite data). */
export function satSystems(s: ApiSnapshot | null | undefined): SatSystem[] {
  return bySystem(s?.receiver?.satellites?.systems ?? [], (x) => x.type);
}

/** The API data to show, or null when there is none or it is stale (older than three poll intervals). */
export function freshApi(api: DeviceApi | null | undefined): DeviceApi | null {
  return api && !api.stale ? api : null;
}

/** Tone of the antenna status: OK is ok, a short circuit or no antenna is bad. */
export function antennaTone(status: string | undefined): Tone {
  if (!status) return 'none';
  const s = status.toLowerCase();
  if (s === 'ok') return 'ok';
  if (s.includes('short') || s.includes('disconnect')) return 'bad';
  return 'warn';
}

/** Tone of the global clock state (LOCKED / SYNC is ok, holdover or warm-up is warn, the rest bad). */
export function clockTone(state: string | undefined): Tone {
  if (!state) return 'none';
  const s = state.toUpperCase();
  if (s === 'LOCKED' || s.includes('SYNC') && !s.includes('NOT')) return 'ok';
  if (s.includes('HOLDOVER') || s.includes('WARM') || s.includes('TRACK')) return 'warn';
  return 'bad';
}

/** Tone of the power supplies: bad when one failed, ok when all report OK. */
export function psuTone(psus: readonly { state: string }[] | undefined, failed: number | undefined): Tone {
  if (!psus || psus.length === 0) return 'none';
  if ((failed ?? 0) > 0) return 'bad';
  return psus.every((p) => /ok/i.test(p.state)) ? 'ok' : 'warn';
}

/** Seconds as "1 d 6 h 34 min" (largest three units). */
export function uptimeText(s: number): string {
  const parts: string[] = [];
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  if (d) parts.push(`${d} d`);
  if (h || d) parts.push(`${h} h`);
  parts.push(`${m} min`);
  return parts.join(' ');
}

/** A number with at most `digits` decimals, trailing zeros dropped. */
export function num(v: number, digits = 1): string {
  return String(Number(v.toFixed(digits)));
}

// --- skyplot ---

/** The skyplot point of a satellite: north up, east right, the zenith in the centre, the horizon at radius r. */
export function polar(azimuthDeg: number, elevationDeg: number, r: number): { x: number; y: number } {
  const el = Math.min(90, Math.max(0, elevationDeg));
  const rr = (r * (90 - el)) / 90;
  const a = (azimuthDeg * Math.PI) / 180;
  return { x: rr * Math.sin(a), y: -rr * Math.cos(a) };
}

type RGB = [number, number, number];
/** The C/N0 scale of the Meinberg web interface: red at 25 dB-Hz, yellow at 37.5, green at 50 and above. */
const LOW: RGB = [215, 48, 39];
const MID: RGB = [254, 224, 139];
const HIGH: RGB = [26, 152, 80];
export const CN0_MIN = 25;
export const CN0_MAX = 50;
/** Satellites that are not locked are grey. */
export const UNLOCKED = '#9ca3af';

const hex = (c: RGB) => '#' + c.map((v) => Math.round(v).toString(16).padStart(2, '0')).join('');
const mix = (a: RGB, b: RGB, t: number): RGB => [0, 1, 2].map((i) => a[i] + (b[i] - a[i]) * t) as RGB;

/** The colour of a satellite by C/N0 (grey when not locked). */
export function cn0Colour(cn0: number, locked: boolean): string {
  if (!locked) return UNLOCKED;
  const t = Math.min(1, Math.max(0, (cn0 - CN0_MIN) / (CN0_MAX - CN0_MIN)));
  return hex(t < 0.5 ? mix(LOW, MID, t * 2) : mix(MID, HIGH, (t - 0.5) * 2));
}

/** The satellites of the skyplot grouped by constellation in display order, each by number. */
export function skyGroups(sats: readonly SkySat[]): { system: string; sats: SkySat[] }[] {
  const m = new Map<string, SkySat[]>();
  for (const s of sats) {
    const k = s.system.toUpperCase();
    m.set(k, [...(m.get(k) ?? []), s]);
  }
  return bySystem([...m.entries()], ([k]) => k).map(([system, list]) => ({
    system,
    sats: [...list].sort((a, b) => a.sv - b.sv),
  }));
}

/** The label of a satellite: constellation letter and number, e.g. G08. */
export function satLabel(s: Pick<SkySat, 'system' | 'sv'>): string {
  return `${systemLetter(s.system)}${String(s.sv).padStart(2, '0')}`;
}
