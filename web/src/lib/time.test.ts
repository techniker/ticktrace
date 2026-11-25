import { describe, expect, it } from 'vitest';
import {
  dateLine,
  dayOfYear,
  isValidTimeZone,
  isoWeek,
  resolveTimeZone,
  utcParts,
  zoneInfo,
  zonedParts,
  zonedTimeToUtc,
} from './time';

const at = (iso: string) => Date.parse(iso);

describe('ISO week and day of year', () => {
  it('2026-12-31 is Thursday of week 53 of 2026, day 365', () => {
    expect(isoWeek(2026, 12, 31)).toEqual({ isoYear: 2026, week: 53 });
    expect(dayOfYear(2026, 12, 31)).toBe(365);
    expect(utcParts(at('2026-12-31T12:00:00Z')).weekday).toBe(4);
  });

  it('2027-01-01 still belongs to week 53 of 2026, day 1', () => {
    expect(isoWeek(2027, 1, 1)).toEqual({ isoYear: 2026, week: 53 });
    expect(dayOfYear(2027, 1, 1)).toBe(1);
    expect(utcParts(at('2027-01-01T00:00:00Z')).weekday).toBe(5);
  });

  it('2020-12-31 is week 53 of the leap year 2020, day 366', () => {
    expect(isoWeek(2020, 12, 31)).toEqual({ isoYear: 2020, week: 53 });
    expect(dayOfYear(2020, 12, 31)).toBe(366);
  });

  it('more boundaries: week 1 can start in December, and 2026-11-23 is week 48, day 327', () => {
    expect(isoWeek(2024, 12, 30)).toEqual({ isoYear: 2025, week: 1 });
    expect(isoWeek(2021, 1, 3)).toEqual({ isoYear: 2020, week: 53 });
    expect(isoWeek(2021, 1, 4)).toEqual({ isoYear: 2021, week: 1 });
    expect(isoWeek(2026, 11, 23)).toEqual({ isoYear: 2026, week: 48 });
    expect(dayOfYear(2026, 11, 23)).toBe(327);
    expect(dayOfYear(2024, 3, 1)).toBe(61);
  });

  it('the date line matches the documented layout', () => {
    expect(dateLine(utcParts(at('2026-11-23T21:23:56.412Z')))).toBe('Monday · 2026-11-23 (ISO week 48, day 327)');
    expect(dateLine(utcParts(at('2027-01-01T00:00:00Z')))).toBe('Friday · 2027-01-01 (ISO week 53, day 1)');
    // Memoised per civil day: repeated and alternating days stay correct.
    expect(dateLine(utcParts(at('2027-01-01T23:59:59.999Z')))).toBe('Friday · 2027-01-01 (ISO week 53, day 1)');
    expect(dateLine(utcParts(at('2027-01-02T00:00:00Z')))).toBe('Saturday · 2027-01-02 (ISO week 53, day 2)');
    expect(dateLine(utcParts(at('2027-01-04T00:00:00Z')))).toBe('Monday · 2027-01-04 (ISO week 1, day 4)');
    expect(dateLine(utcParts(at('2026-11-23T00:00:00Z')))).toBe('Monday · 2026-11-23 (ISO week 48, day 327)');
  });
});

describe('UTC civil parts', () => {
  it('splits a timestamp arithmetically, including before 1970', () => {
    expect(utcParts(at('2026-11-23T21:23:56.412Z'))).toEqual({
      year: 2026, month: 11, day: 23, hour: 21, minute: 23, second: 56, millisecond: 412, weekday: 1,
    });
    expect(utcParts(at('1969-12-31T23:59:59.999Z'))).toEqual({
      year: 1969, month: 12, day: 31, hour: 23, minute: 59, second: 59, millisecond: 999, weekday: 3,
    });
    expect(utcParts(at('2024-02-29T00:00:00Z'))).toMatchObject({ year: 2024, month: 2, day: 29, weekday: 4 });
  });
});

describe('Europe/Berlin DST transitions', () => {
  const tz = 'Europe/Berlin';

  it('spring forward 2026-03-29: 01:59:59.999 CET is followed by 03:00:00 CEST', () => {
    const before = zonedParts(at('2026-03-29T00:59:59.999Z'), tz);
    expect(before).toMatchObject({ year: 2026, month: 3, day: 29, hour: 1, minute: 59, second: 59, millisecond: 999 });
    expect(zoneInfo(at('2026-03-29T00:59:59.999Z'), tz)).toEqual({ offsetMinutes: 60, abbr: 'CET', offset: '+01:00' });

    const after = zonedParts(at('2026-03-29T01:00:00Z'), tz);
    expect(after).toMatchObject({ year: 2026, month: 3, day: 29, hour: 3, minute: 0, second: 0, millisecond: 0 });
    expect(zoneInfo(at('2026-03-29T01:00:00Z'), tz)).toEqual({ offsetMinutes: 120, abbr: 'CEST', offset: '+02:00' });

    expect(isoWeek(after.year, after.month, after.day)).toEqual({ isoYear: 2026, week: 13 });
    expect(dayOfYear(after.year, after.month, after.day)).toBe(88);
  });

  it('fall back 2026-10-25: the hour 02:00–03:00 occurs twice, first CEST then CET', () => {
    const first = at('2026-10-25T00:30:00Z');
    const second = at('2026-10-25T01:30:00Z');
    expect(zonedParts(first, tz)).toMatchObject({ day: 25, hour: 2, minute: 30, second: 0 });
    expect(zonedParts(second, tz)).toMatchObject({ day: 25, hour: 2, minute: 30, second: 0 });
    expect(zoneInfo(first, tz)).toEqual({ offsetMinutes: 120, abbr: 'CEST', offset: '+02:00' });
    expect(zoneInfo(second, tz)).toEqual({ offsetMinutes: 60, abbr: 'CET', offset: '+01:00' });

    expect(zonedParts(at('2026-10-25T00:59:59.999Z'), tz)).toMatchObject({ hour: 2, minute: 59, second: 59, millisecond: 999 });
    expect(zonedParts(at('2026-10-25T01:00:00Z'), tz)).toMatchObject({ hour: 2, minute: 0, second: 0, millisecond: 0 });

    const p = zonedParts(second, tz);
    expect(isoWeek(p.year, p.month, p.day)).toEqual({ isoYear: 2026, week: 43 });
    expect(dayOfYear(p.year, p.month, p.day)).toBe(298);
  });

  it('the local civil date follows the zone, not UTC, around midnight', () => {
    const ms = at('2026-12-31T23:30:00Z'); // 00:30 on 2027-01-01 in Berlin
    expect(zonedParts(ms, tz)).toMatchObject({ year: 2027, month: 1, day: 1, hour: 0, minute: 30, weekday: 5 });
    expect(utcParts(ms)).toMatchObject({ year: 2026, month: 12, day: 31, hour: 23 });
  });

  it('converts a zoned wall time back to UTC on both sides of a transition', () => {
    expect(zonedTimeToUtc(2026, 3, 30, 3, 17, 23, tz)).toBe(at('2026-03-30T01:17:23Z'));
    expect(zonedTimeToUtc(2026, 3, 28, 3, 17, 23, tz)).toBe(at('2026-03-28T02:17:23Z'));
    expect(zonedTimeToUtc(2026, 10, 25, 3, 17, 23, tz)).toBe(at('2026-10-25T02:17:23Z'));
    expect(zonedTimeToUtc(2026, 10, 24, 3, 17, 23, tz)).toBe(at('2026-10-24T01:17:23Z'));
  });
});

describe('zone labels', () => {
  it('uses a real abbreviation where one exists and the numeric offset otherwise', () => {
    const ms = at('2026-07-01T12:00:00Z');
    expect(zoneInfo(ms, 'America/New_York')).toEqual({ offsetMinutes: -240, abbr: 'EDT', offset: '−04:00' });
    expect(zoneInfo(ms, 'Europe/London')).toEqual({ offsetMinutes: 60, abbr: 'BST', offset: '+01:00' });
    expect(zoneInfo(ms, 'Asia/Kolkata')).toEqual({ offsetMinutes: 330, abbr: null, offset: '+05:30' });
    expect(zoneInfo(ms, 'UTC')).toEqual({ offsetMinutes: 0, abbr: 'UTC', offset: '+00:00' });
  });
});

describe('timezone resolution', () => {
  it('validates IANA names', () => {
    expect(isValidTimeZone('Europe/Berlin')).toBe(true);
    expect(isValidTimeZone('UTC')).toBe(true);
    expect(isValidTimeZone('Mars/Olympus')).toBe(false);
    expect(isValidTimeZone('')).toBe(false);
  });

  it('kiosk tz beats display_tz beats the browser; invalid values are skipped', () => {
    expect(resolveTimeZone('Asia/Tokyo', 'Europe/Berlin', 'America/Chicago')).toBe('Asia/Tokyo');
    expect(resolveTimeZone('Nope/Nope', 'Europe/Berlin', 'America/Chicago')).toBe('Europe/Berlin');
    expect(resolveTimeZone(null, null, 'America/Chicago')).toBe('America/Chicago');
    expect(resolveTimeZone(null, 'Bad/Zone', 'Bad/Too')).toBe('UTC');
  });
});
