// Units for the admin forms. The API takes durations as whole nanoseconds;
// a person types "1.5 ms". The conversion works on the decimal digits, not
// on floating point, so what is typed is what is sent, exactly.

export type DurationUnit = 'ns' | 'µs' | 'ms' | 's';

export const DURATION_UNITS: readonly DurationUnit[] = ['ns', 'µs', 'ms', 's'];

/** Decimal digits of a nanosecond within each unit. */
const DIGITS: Record<DurationUnit, number> = { ns: 0, µs: 3, ms: 6, s: 9 };

const DECIMAL = /^(\d*)(?:\.(\d*))?$/;

/**
 * A typed non-negative decimal in unit as whole nanoseconds, or null when it
 * is not a number, is negative, or is not a whole number of nanoseconds.
 */
export function toNs(text: string, unit: DurationUnit): number | null {
  const m = DECIMAL.exec(text.trim());
  if (!m) return null;
  const int = m[1] ?? '';
  const frac = (m[2] ?? '').replace(/0+$/, '');
  if (int === '' && (m[2] ?? '') === '') return null;
  const digits = DIGITS[unit];
  if (frac.length > digits) return null;
  const ns = BigInt((int === '' ? '0' : int) + frac.padEnd(digits, '0'));
  return ns <= BigInt(Number.MAX_SAFE_INTEGER) ? Number(ns) : null;
}

function inUnit(ns: number, unit: DurationUnit): string {
  const scale = 10 ** DIGITS[unit];
  const int = Math.floor(ns / scale);
  const frac = String(ns % scale)
    .padStart(DIGITS[unit], '0')
    .replace(/0+$/, '');
  return frac === '' || DIGITS[unit] === 0 ? String(int) : `${int}.${frac}`;
}

/**
 * Whole nanoseconds (not negative) in the shortest exact form: the largest
 * unit in which the value is at least 1 and has at most three decimals.
 */
export function fromNs(ns: number): { value: string; unit: DurationUnit } {
  if (ns === 0) return { value: '0', unit: 'ms' };
  for (const unit of ['s', 'ms', 'µs'] as const) {
    const scale = 10 ** DIGITS[unit];
    if (ns >= scale && ns % (scale / 1000) === 0) return { value: inUnit(ns, unit), unit };
  }
  return { value: String(ns), unit: 'ns' };
}

const MINUS = '−';

/** A nanosecond value for reading, exact, with its unit; an en dash for none. */
export function showNs(ns: number | null | undefined): string {
  if (ns === null || ns === undefined) return '–';
  const f = fromNs(Math.abs(ns));
  return `${ns < 0 ? MINUS : ''}${f.value} ${f.unit}`;
}

/** A span such as the duration of a poll. */
export const durationText = (ns: number): string => showNs(ns);

/** A temperature limit: whole degrees Celsius, or empty for none. */
export function parseTemp(text: string): { ok: true; value: number | null } | { ok: false } {
  const t = text.trim();
  if (t === '') return { ok: true, value: null };
  return /^-?\d{1,4}$/.test(t) ? { ok: true, value: Number(t) } : { ok: false };
}

const DAY = 86400;
const HOUR = 3600;

/** Seconds as the retention text the server parses: "30d", "36h", "forever". */
export function retentionInput(seconds: number): string {
  if (seconds === 0) return 'forever';
  if (seconds % DAY === 0) return `${seconds / DAY}d`;
  if (seconds % HOUR === 0) return `${seconds / HOUR}h`;
  if (seconds % 60 === 0) return `${seconds / 60}m`;
  return `${seconds}s`;
}

/** Seconds of retention for reading. */
export function retentionText(seconds: number): string {
  if (seconds === 0) return 'forever';
  if (seconds % DAY === 0) return seconds === DAY ? '1 day' : `${seconds / DAY} days`;
  if (seconds % HOUR === 0) return seconds === HOUR ? '1 hour' : `${seconds / HOUR} hours`;
  return `${seconds} s`;
}
