// Number and time formatting for the server cards.
//
// Values are integer nanoseconds. A value with an uncertainty is shown as
// θ ± u at a resolution r set by u (two significant digits of u). θ is
// rounded to the nearest multiple of r, and the shown u is u plus the
// distance that rounding moved θ, rounded UP to a multiple of r:
// u′ = ceil_r(u + |θ − θ′|). So the shown interval [θ′ − u′, θ′ + u′]
// always contains the measured one [θ − u, θ + u]. Digits are produced from
// the integer by string arithmetic, so no float rounding adds or drops
// precision.

interface Unit {
  exp: number;
  name: string;
}

const UNITS: readonly Unit[] = [
  { exp: 0, name: 'ns' },
  { exp: 3, name: 'µs' },
  { exp: 6, name: 'ms' },
  { exp: 9, name: 's' },
];

/** The unit in which a magnitude (ns, ≥ 0) reads with 1 to 3 integer digits. */
function unitFor(mag: number): Unit {
  if (mag >= 1e9) return UNITS[3];
  if (mag >= 1e6) return UNITS[2];
  if (mag >= 1e3) return UNITS[1];
  return UNITS[0];
}

/** Number of decimal digits of a non-negative integer (0 has one). */
function digits(n: number): number {
  return String(Math.trunc(Math.abs(n))).length;
}

/** The minus sign used in numbers (U+2212), not the hyphen. */
export const MINUS = '−';

function sign(v: number): string {
  if (v > 0) return '+';
  if (v < 0) return MINUS;
  return '';
}

/**
 * The decimal of |ns| in the unit 10^unitExp ns with exactly `decimals`
 * fraction digits. Digits beyond `decimals` are cut, so callers pass values
 * that are already multiples of 10^(unitExp − decimals).
 */
function scaled(ns: number, unitExp: number, decimals: number): string {
  let s = String(Math.trunc(Math.abs(ns)));
  if (unitExp === 0) return s;
  s = s.padStart(unitExp + 1, '0');
  const int = s.slice(0, s.length - unitExp);
  const frac = s.slice(s.length - unitExp, s.length - unitExp + decimals);
  return decimals > 0 ? `${int}.${frac}` : int;
}

export interface Uncertain {
  /** Signed value without unit, e.g. "+123.5". */
  value: string;
  /** Uncertainty without unit, rounded up, e.g. "1.6". */
  u: string;
  unit: string;
  /** "+123.5 ± 1.6 µs" */
  text: string;
}

/** The resolution (ns, a power of ten ≥ 1) for an uncertainty u: two significant digits. */
export function resolutionFor(uNs: number): number {
  if (!(uNs > 0)) return 1;
  const e = digits(uNs) - 2;
  return e <= 0 ? 1 : 10 ** e;
}

/** The resolution for u and u rounded up to it (never down). */
function upTo(uNs: number): { r: number; rExp: number; uDisp: number } {
  const u = Math.max(0, Math.ceil(uNs));
  const r = resolutionFor(u);
  return { r, rExp: digits(r) - 1, uDisp: Math.ceil(u / r) * r };
}

/** v rounded to the nearest multiple of r (half away from zero). */
function roundTo(v: number, r: number): number {
  return Math.round(Math.abs(v) / r) * r * Math.sign(v);
}

/** value ± u, see the file comment. u must be ≥ 0. */
export function formatUncertain(valueNs: number, uNs: number): Uncertain {
  const { r, rExp } = upTo(uNs);
  const vDisp = roundTo(valueNs, r);
  // u padded by the rounding of θ, then up to r (see the file comment).
  const uDisp = Math.ceil((Math.max(0, Math.ceil(uNs)) + Math.abs(valueNs - vDisp)) / r) * r;
  const unit = unitFor(Math.max(Math.abs(vDisp), uDisp));
  const dec = Math.max(0, unit.exp - rExp);
  const value = sign(vDisp) + scaled(vDisp, unit.exp, dec);
  const us = scaled(uDisp, unit.exp, dec);
  return { value, u: us, unit: unit.name, text: `${value} ± ${us} ${unit.name}` };
}

/**
 * A range of measured values ("+120 to +130 µs") at the resolution of the
 * uncertainty uNs (the largest u of the values), rounded exactly as
 * formatUncertain rounds θ, so it never shows more digits than the
 * measurements support.
 */
export function formatRange(loNs: number, hiNs: number, uNs: number): string {
  const { r, rExp, uDisp } = upTo(uNs);
  const lo = roundTo(loNs, r);
  const hi = roundTo(hiNs, r);
  const unit = unitFor(Math.max(Math.abs(lo), Math.abs(hi), uDisp));
  const dec = Math.max(0, unit.exp - rExp);
  const f = (v: number) => sign(v) + scaled(v, unit.exp, dec);
  return `${f(lo)} to ${f(hi)} ${unit.name}`;
}

/** A magnitude (ns) rounded to `sig` significant digits, e.g. δ or root distance. */
export function formatSig(ns: number, sig = 3): string {
  const n = Math.round(ns);
  const d = digits(n);
  let r = d > sig ? 10 ** (d - sig) : 1;
  let v = roundTo(n, r);
  // Rounding can carry into a new digit (999 500 → 1 000 000): one more
  // digit of resolution keeps it at `sig` significant digits.
  if (digits(v) > Math.max(d, sig)) {
    r *= 10;
    v = roundTo(n, r);
  }
  const unit = unitFor(Math.abs(v));
  const dec = Math.max(0, unit.exp - (digits(r) - 1));
  return `${v < 0 ? MINUS : ''}${scaled(v, unit.exp, dec)} ${unit.name}`;
}

/** An exact integer ns value in a readable unit, trailing zeros trimmed (signed). */
export function formatExactNs(ns: number): string {
  const unit = unitFor(Math.abs(ns));
  let s = scaled(ns, unit.exp, unit.exp);
  if (s.includes('.')) s = s.replace(/0+$/, '').replace(/\.$/, '');
  return `${sign(ns)}${s} ${unit.name}`;
}

/** A plain number with `sig` significant digits (rates). */
export function formatCount(v: number, sig = 3): string {
  if (!Number.isFinite(v)) return '—';
  if (v === 0) return '0';
  const s = Number(v.toPrecision(sig));
  return Math.abs(s) >= 10 ** sig ? String(Math.round(s)) : String(s);
}

/** RFC 5905 leap indicator meanings. */
export function liMeaning(li: number): string {
  switch (li) {
    case 0:
      return 'no warning';
    case 1:
      return 'last minute of the day has 61 seconds';
    case 2:
      return 'last minute of the day has 59 seconds';
    case 3:
      return 'unknown (clock unsynchronized)';
    default:
      return 'invalid';
  }
}

/** Decimal-string Unix nanoseconds to Unix milliseconds (exact to the ms). */
export function nsToMs(tNs: string): number {
  return Number(BigInt(tNs) / 1_000_000n);
}

/** "2026-11-24 10:00:00 UTC" */
export function utcString(ms: number): string {
  const iso = new Date(ms).toISOString();
  return `${iso.slice(0, 10)} ${iso.slice(11, 19)} UTC`;
}

/** "12 s ago", "5 min ago", "3 h ago", "2 d ago". Times ahead of the device clock read "0 s ago". */
export function relTime(ms: number, nowMs: number): string {
  const s = Math.max(0, Math.floor((nowMs - ms) / 1000));
  if (s < 60) return `${s} s ago`;
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86_400) return `${Math.floor(s / 3600)} h ago`;
  return `${Math.floor(s / 86_400)} d ago`;
}

/** A duration in seconds, e.g. the averaging window of a rate. */
export function formatDurationS(s: number): string {
  if (s < 120) return `${formatCount(s)} s`;
  if (s < 7200) return `${formatCount(s / 60)} min`;
  return `${formatCount(s / 3600)} h`;
}

/**
 * Tick increments (ns) for a chart axis whose data has the given resolution
 * (ns, ≥ 1): 1, 2 and 5 × 10^k from the resolution up. uPlot picks from
 * these only, so no tick step is finer than the data supports.
 */
export function axisIncrs(resolutionNs: number): number[] {
  const out: number[] = [];
  const floor = Math.max(1, resolutionNs);
  for (let e = 0; e <= 13; e++) {
    for (const m of [1, 2, 5]) {
      const v = m * 10 ** e;
      if (v >= floor) out.push(v);
    }
  }
  return out;
}

/**
 * Axis tick labels for values in ns: one unit for the whole axis (by the
 * largest tick) and the decimals of the increment in that unit, so a tick
 * never shows a digit finer than the step. Ticks are rounded to the step.
 */
export function formatAxisNs(splits: readonly number[], incrNs: number): string[] {
  const incr = Math.max(1, Math.round(incrNs));
  const vals = splits.map((v) => Math.round(v / incr) * incr);
  const unit = unitFor(Math.max(0, ...vals.map((v) => Math.abs(v))));
  const dec = Math.max(0, unit.exp - (digits(incr) - 1));
  return vals.map((v) => `${sign(v)}${scaled(v, unit.exp, dec)} ${unit.name}`);
}

/**
 * Time-axis tick labels in UTC (splits and increment in Unix seconds), 24 h
 * clock: "HH:MM" (with seconds when the step is under a minute) and the date
 * "MM-DD" below the first tick and at each day change; "MM-DD" with the year
 * below the first tick and at year changes when the step is a day or more.
 */
export function formatTimeTicks(splits: readonly number[], incrS: number): string[] {
  let prevDay = '';
  let prevYear = '';
  return splits.map((s) => {
    const iso = new Date(Math.round(s * 1000)).toISOString();
    const day = iso.slice(0, 10);
    if (incrS >= 86_400) {
      const year = iso.slice(0, 4);
      const label = year !== prevYear ? `${day.slice(5)}\n${year}` : day.slice(5);
      prevYear = year;
      return label;
    }
    const clock = incrS < 60 ? iso.slice(11, 19) : iso.slice(11, 16);
    const label = day !== prevDay ? `${clock}\n${day.slice(5)}` : clock;
    prevDay = day;
    return label;
  });
}

/**
 * The value range of a linear ns axis: the data range plus 5 % padding,
 * widened to at least four resolution steps (else no tick, whose step is
 * never finer than the resolution, would fall inside), snapped outward to
 * the resolution.
 */
export function nsAxisRange(min: number | null, max: number | null, resolutionNs: number): [number, number] {
  const r = Math.max(1, resolutionNs);
  if (min === null || max === null || !Number.isFinite(min) || !Number.isFinite(max)) return [-2 * r, 2 * r];
  let lo = min;
  let hi = max;
  const pad = (hi - lo) * 0.05;
  lo -= pad;
  hi += pad;
  if (hi - lo < 4 * r) {
    const c = (lo + hi) / 2;
    lo = c - 2 * r;
    hi = c + 2 * r;
  }
  return [Math.floor(lo / r) * r, Math.ceil(hi / r) * r];
}

/**
 * Tick increments for a plain (unitless) axis whose data has the given
 * resolution: 1, 2 and 5 × 10^k from the resolution up.
 */
export function plainIncrs(resolution: number): number[] {
  const out: number[] = [];
  const floor = resolution > 0 ? resolution : 1e-6;
  for (let e = -6; e <= 9; e++) {
    for (const m of [1, 2, 5]) {
      const v = Number((m * 10 ** e).toPrecision(1));
      if (v >= floor * (1 - 1e-9)) out.push(v);
    }
  }
  return out;
}

/** Plain tick labels with the decimals of the increment (never finer). */
export function formatAxisPlain(splits: readonly number[], incr: number): string[] {
  const dec = Math.max(0, -Math.floor(Math.log10(incr) + 1e-9));
  return splits.map((v) => {
    const s = (Math.round(v / incr) * incr).toFixed(dec);
    return s.startsWith('-') ? MINUS + s.slice(1) : s;
  });
}
