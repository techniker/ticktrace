import { describe, expect, it } from 'vitest';
import { durationText, fromNs, parseTemp, retentionInput, retentionText, showNs, toNs, type DurationUnit } from './units';

describe('toNs: a typed duration as exact nanoseconds', () => {
  it('converts by unit without floating point', () => {
    expect(toNs('1', 'ns')).toBe(1);
    expect(toNs('1', 'µs')).toBe(1_000);
    expect(toNs('1', 'ms')).toBe(1_000_000);
    expect(toNs('1', 's')).toBe(1_000_000_000);
    expect(toNs('1.5', 'ms')).toBe(1_500_000);
    expect(toNs('0.000001', 'ms')).toBe(1);
    expect(toNs('0.1', 'µs')).toBe(100);
    // 0.3 s is not 299999999.99999994 ns.
    expect(toNs('0.3', 's')).toBe(300_000_000);
    expect(toNs('1.234567891', 's')).toBe(1_234_567_891);
    expect(toNs('3600', 's')).toBe(3_600_000_000_000);
    expect(toNs(' 250 ', 'µs')).toBe(250_000);
    expect(toNs('0', 'ms')).toBe(0);
    expect(toNs('.5', 'ms')).toBe(500_000);
  });

  it('refuses what cannot be an exact, non-negative number of nanoseconds', () => {
    for (const [v, u] of [
      ['', 'ms'],
      ['abc', 'ms'],
      ['-1', 'ms'],
      ['1e3', 'ms'],
      ['1,5', 'ms'],
      ['0.5', 'ns'], // half a nanosecond
      ['0.0000001', 'ms'], // 0.1 ns
      ['1.2.3', 's'],
      ['.', 's'],
      ['99999999999999999999', 's'], // beyond exact integers
    ] as [string, DurationUnit][]) {
      expect(toNs(v, u), `${v} ${u}`).toBeNull();
    }
  });
});

describe('fromNs: the shortest exact form', () => {
  it('picks the largest unit that needs no more than three decimals', () => {
    expect(fromNs(1_000_000)).toEqual({ value: '1', unit: 'ms' });
    expect(fromNs(1_500_000)).toEqual({ value: '1.5', unit: 'ms' });
    expect(fromNs(2_000_000_000)).toEqual({ value: '2', unit: 's' });
    expect(fromNs(250_000)).toEqual({ value: '250', unit: 'µs' });
    expect(fromNs(1_234_567)).toEqual({ value: '1234.567', unit: 'µs' });
    expect(fromNs(1_234_567_891)).toEqual({ value: '1234567.891', unit: 'µs' });
    expect(fromNs(7)).toEqual({ value: '7', unit: 'ns' });
    expect(fromNs(0)).toEqual({ value: '0', unit: 'ms' });
  });

  it('round-trips exactly', () => {
    for (const ns of [0, 1, 999, 1000, 1001, 123_456_789, 16_000_000_000, 3_600_000_000_000, 5_000_000, 100]) {
      const f = fromNs(ns);
      expect(toNs(f.value, f.unit), String(ns)).toBe(ns);
    }
  });
});

describe('showNs', () => {
  it('writes a value with its unit, exactly', () => {
    expect(showNs(1_500_000)).toBe('1.5 ms');
    expect(showNs(-250_000)).toBe('−250 µs');
    expect(showNs(null)).toBe('–');
  });
});

describe('parseTemp', () => {
  it('takes whole degrees Celsius, empty for none', () => {
    expect(parseTemp('')).toEqual({ ok: true, value: null });
    expect(parseTemp(' 45 ')).toEqual({ ok: true, value: 45 });
    expect(parseTemp('-10')).toEqual({ ok: true, value: -10 });
    expect(parseTemp('45.5').ok).toBe(false);
    expect(parseTemp('warm').ok).toBe(false);
  });
});

describe('retention', () => {
  it('writes seconds the way the server reads them', () => {
    expect(retentionInput(0)).toBe('forever');
    expect(retentionInput(30 * 86400)).toBe('30d');
    expect(retentionInput(36 * 3600)).toBe('36h');
    expect(retentionInput(90 * 60)).toBe('90m');
    expect(retentionInput(45)).toBe('45s');
  });

  it('and for reading', () => {
    expect(retentionText(0)).toBe('forever');
    expect(retentionText(86400)).toBe('1 day');
    expect(retentionText(365 * 86400)).toBe('365 days');
    expect(retentionText(36 * 3600)).toBe('36 hours');
    expect(retentionText(3600)).toBe('1 hour');
    expect(retentionText(90)).toBe('90 s');
  });

  it('durationText covers the short spans of a test', () => {
    expect(durationText(1_500_000_000)).toBe('1.5 s');
    expect(durationText(250_000)).toBe('250 µs');
  });
});
