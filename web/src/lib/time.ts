// Calendar arithmetic for the clock faces.
//
// UTC civil parts come from plain integer arithmetic on the timestamp. A
// zone's parts are the UTC parts of (timestamp + zone offset), where only the
// offset and the abbreviation come from Intl (cached per minute, since real
// offset changes fall on whole minutes). ISO week and day of year are
// computed here because Intl provides neither.

export interface CivilParts {
  year: number;
  /** 1–12 */
  month: number;
  /** 1–31 */
  day: number;
  hour: number;
  minute: number;
  second: number;
  millisecond: number;
  /** ISO weekday: 1 = Monday … 7 = Sunday */
  weekday: number;
}

export const WEEKDAYS = ['Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday', 'Sunday'];
export const MONTHS = [
  'January', 'February', 'March', 'April', 'May', 'June',
  'July', 'August', 'September', 'October', 'November', 'December',
];

const DAY_MS = 86_400_000;

/** Days since 1970-01-01 of a proleptic Gregorian date (H. Hinnant's days_from_civil). */
export function daysFromCivil(y: number, m: number, d: number): number {
  y -= m <= 2 ? 1 : 0;
  const era = Math.floor(y / 400);
  const yoe = y - era * 400;
  const doy = Math.floor((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5) + d - 1;
  const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy;
  return era * 146_097 + doe - 719_468;
}

/** UTC civil parts of a Unix ms timestamp; fills `out` when given (no allocation). */
export function utcParts(ms: number, out?: CivilParts): CivilParts {
  const p = out ?? ({} as CivilParts);
  const days = Math.floor(ms / DAY_MS);
  let rem = ms - days * DAY_MS; // 0 ≤ rem < DAY_MS
  p.hour = Math.floor(rem / 3_600_000);
  rem -= p.hour * 3_600_000;
  p.minute = Math.floor(rem / 60_000);
  rem -= p.minute * 60_000;
  p.second = Math.floor(rem / 1000);
  p.millisecond = Math.floor(rem - p.second * 1000);
  // civil_from_days
  const z = days + 719_468;
  const era = Math.floor(z / 146_097);
  const doe = z - era * 146_097;
  const yoe = Math.floor((doe - Math.floor(doe / 1460) + Math.floor(doe / 36_524) - Math.floor(doe / 146_096)) / 365);
  const doy = doe - (365 * yoe + Math.floor(yoe / 4) - Math.floor(yoe / 100));
  const mp = Math.floor((5 * doy + 2) / 153);
  p.day = doy - Math.floor((153 * mp + 2) / 5) + 1;
  p.month = mp < 10 ? mp + 3 : mp - 9;
  p.year = yoe + era * 400 + (p.month <= 2 ? 1 : 0);
  p.weekday = ((((days + 3) % 7) + 7) % 7) + 1; // 1970-01-01 was a Thursday
  return p;
}

/** Day of the year, 1–366. */
export function dayOfYear(y: number, m: number, d: number): number {
  return daysFromCivil(y, m, d) - daysFromCivil(y, 1, 1) + 1;
}

/**
 * ISO 8601 week: weeks start on Monday and week 1 is the one containing the
 * year's first Thursday, so early January can belong to the previous ISO
 * year and late December to the next.
 */
export function isoWeek(y: number, m: number, d: number): { isoYear: number; week: number } {
  const days = daysFromCivil(y, m, d);
  const wd = ((((days + 3) % 7) + 7) % 7) + 1;
  const thursday = days + 4 - wd; // the Thursday of this week decides the year
  const isoYear = utcParts(thursday * DAY_MS).year;
  const week = Math.floor((thursday - daysFromCivil(isoYear, 1, 1)) / 7) + 1;
  return { isoYear, week };
}

export const pad2 = (n: number): string => (n < 10 ? '0' : '') + n;
export const pad3 = (n: number): string => (n < 10 ? '00' : n < 100 ? '0' : '') + n;

export function isoDate(p: CivilParts): string {
  return `${p.year}-${pad2(p.month)}-${pad2(p.day)}`;
}

let dateLineKey = NaN;
let dateLineText = '';

/** "Monday · 2026-11-23 (ISO week 48, day 327)"; memoised per civil day (it is called every frame). */
export function dateLine(p: CivilParts): string {
  const key = (p.year * 100 + p.month) * 100 + p.day;
  if (key !== dateLineKey) {
    const { week } = isoWeek(p.year, p.month, p.day);
    dateLineText = `${WEEKDAYS[p.weekday - 1]} · ${isoDate(p)} (ISO week ${week}, day ${dayOfYear(p.year, p.month, p.day)})`;
    dateLineKey = key;
  }
  return dateLineText;
}

/** HH:MM, HH:MM:SS or HH:MM:SS.mmm */
export function hms(p: CivilParts, seconds = true, millis = false): string {
  let s = `${pad2(p.hour)}:${pad2(p.minute)}`;
  if (seconds) s += `:${pad2(p.second)}`;
  if (seconds && millis) s += `.${pad3(p.millisecond)}`;
  return s;
}

// --- zones ------------------------------------------------------------------

export interface ZoneInfo {
  offsetMinutes: number;
  /** A real abbreviation such as CET or EDT; null where Intl only has "GMT+5:30". */
  abbr: string | null;
  /** "+01:00", "−04:00" (true minus sign) */
  offset: string;
}

const formatters = new Map<string, Intl.DateTimeFormat>();
function formatter(locale: string, tz: string, name: 'short' | 'longOffset'): Intl.DateTimeFormat {
  const key = `${locale}|${tz}|${name}`;
  let f = formatters.get(key);
  if (!f) {
    f = new Intl.DateTimeFormat(locale, { timeZone: tz, timeZoneName: name });
    formatters.set(key, f);
  }
  return f;
}

function zoneName(ms: number, locale: string, tz: string, name: 'short' | 'longOffset'): string {
  for (const part of formatter(locale, tz, name).formatToParts(ms)) if (part.type === 'timeZoneName') return part.value;
  return '';
}

const NUMERIC = /^(?:GMT|UTC)[+\-−]/;

function computeZone(ms: number, tz: string): ZoneInfo {
  const long = zoneName(ms, 'en-US', tz, 'longOffset'); // "GMT+01:00", "GMT-04:00", "GMT"
  const m = /([+\-−])(\d{1,2})(?::?(\d{2}))?/.exec(long);
  const sign = m && m[1] !== '+' ? -1 : 1;
  const offsetMinutes = m ? sign * (Number(m[2]) * 60 + Number(m[3] ?? 0)) : 0;
  const abs = Math.abs(offsetMinutes);
  const offset = `${offsetMinutes < 0 ? '−' : '+'}${pad2(Math.floor(abs / 60))}:${pad2(abs % 60)}`;
  // en-US knows EST/PDT, en-GB knows CET/BST; neither has a name for every zone.
  let abbr: string | null = zoneName(ms, 'en-US', tz, 'short');
  if (NUMERIC.test(abbr)) abbr = zoneName(ms, 'en-GB', tz, 'short');
  if (NUMERIC.test(abbr) || abbr === '') abbr = null;
  return { offsetMinutes, abbr, offset };
}

const zoneCache = new Map<string, { minute: number; info: ZoneInfo }>();

/** Offset and labels of a zone at an instant; cached per zone and minute. */
export function zoneInfo(ms: number, tz: string): ZoneInfo {
  const minute = Math.floor(ms / 60_000);
  const c = zoneCache.get(tz);
  if (c && c.minute === minute) return c.info;
  const info = computeZone(ms, tz);
  zoneCache.set(tz, { minute, info });
  return info;
}

/** Civil parts in a zone; fills `out` when given. */
export function zonedParts(ms: number, tz: string, out?: CivilParts): CivilParts {
  return utcParts(ms + zoneInfo(ms, tz).offsetMinutes * 60_000, out);
}

/** "CET (UTC+01:00)", or "UTC+05:30" when the zone has no abbreviation. */
export function zoneLabel(z: ZoneInfo): string {
  if (z.abbr === 'UTC' && z.offsetMinutes === 0) return 'UTC';
  return z.abbr ? `${z.abbr} (UTC${z.offset})` : `UTC${z.offset}`;
}

/**
 * The instant at which the zone's wall clock reads the given time: the
 * offset is looked up at a first guess and once more at the result, which
 * settles it outside transitions. Within a repeated hour it returns one of
 * the two occurrences; a time inside a skipped hour has no exact answer.
 * The nightly reload's 03:17:23 lies outside the usual 02:00–03:00 change.
 */
export function zonedTimeToUtc(y: number, mo: number, d: number, h: number, mi: number, s: number, tz: string): number {
  const wall = daysFromCivil(y, mo, d) * DAY_MS + ((h * 60 + mi) * 60 + s) * 1000;
  let t = wall - zoneInfo(wall, tz).offsetMinutes * 60_000;
  t = wall - zoneInfo(t, tz).offsetMinutes * 60_000;
  return t;
}

export function isValidTimeZone(tz: string | null | undefined): tz is string {
  if (!tz) return false;
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: tz });
    return true;
  } catch {
    return false;
  }
}

/** Kiosk ?tz, then the admin's display_tz, then the browser's zone; UTC if none is valid. */
export function resolveTimeZone(kiosk: string | null, display: string | null, browser: string | null): string {
  for (const tz of [kiosk, display, browser]) if (isValidTimeZone(tz)) return tz;
  return 'UTC';
}

export function browserTimeZone(): string | null {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone ?? null;
  } catch {
    return null;
  }
}
