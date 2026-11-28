import { describe, expect, it } from 'vitest';
import {
  antennaTone,
  bySystem,
  clockTone,
  cn0Colour,
  freshApi,
  num,
  polar,
  psuTone,
  satLabel,
  skyGroups,
  systemName,
  uptimeText,
  UNLOCKED,
} from './deviceapi';
import type { DeviceApi, SkySat } from './api';

describe('deviceapi helpers', () => {
  it('names and orders constellations', () => {
    expect(systemName('GALILEO')).toBe('Galileo');
    expect(systemName('BEIDOU')).toBe('BeiDou');
    expect(systemName('NAVIC')).toBe('NAVIC');
    expect(bySystem(['BEIDOU', 'NAVIC', 'GALILEO', 'GPS', 'GLONASS'], (x) => x)).toEqual(['GPS', 'GLONASS', 'GALILEO', 'BEIDOU', 'NAVIC']);
  });

  it('tones', () => {
    expect(antennaTone('OK')).toBe('ok');
    expect(antennaTone('short circuit')).toBe('bad');
    expect(antennaTone('disconnected')).toBe('bad');
    expect(antennaTone(undefined)).toBe('none');
    expect(clockTone('LOCKED')).toBe('ok');
    expect(clockTone('HOLDOVER')).toBe('warn');
    expect(clockTone('NOT SYNC')).toBe('bad');
    expect(psuTone([{ state: 'Power OK' }, { state: 'Power OK' }], 0)).toBe('ok');
    expect(psuTone([{ state: 'Power OK' }, { state: 'Power fail' }], 1)).toBe('bad');
    expect(psuTone([], 0)).toBe('none');
  });

  it('drops stale data', () => {
    const api = { t_ns: '1', age_s: 1, poll_interval_s: 60, stale: false, snapshot: {} } as DeviceApi;
    expect(freshApi(api)).toBe(api);
    expect(freshApi({ ...api, stale: true })).toBeNull();
    expect(freshApi(null)).toBeNull();
  });

  it('formats', () => {
    expect(uptimeText(110062)).toBe('1 d 6 h 34 min');
    expect(uptimeText(59)).toBe('0 min');
    expect(num(8.74)).toBe('8.7');
    expect(num(41.0)).toBe('41');
  });

  it('places satellites north up, east right, zenith in the centre', () => {
    const r = 100;
    const z = polar(123, 90, r);
    expect(Math.hypot(z.x, z.y)).toBeCloseTo(0);
    const n = polar(0, 0, r);
    expect(n.x).toBeCloseTo(0);
    expect(n.y).toBeCloseTo(-100);
    const e = polar(90, 30, r);
    expect(e.x).toBeCloseTo(66.667, 2);
    expect(e.y).toBeCloseTo(0);
    const below = polar(180, -5, r);
    expect(below.y).toBeCloseTo(100, 5); // clamped to the horizon
  });

  it('colours by C/N0 like the device: red, yellow, green; grey when not locked', () => {
    expect(cn0Colour(20, true)).toBe('#d73027');
    expect(cn0Colour(25, true)).toBe('#d73027');
    expect(cn0Colour(37.5, true)).toBe('#fee08b');
    expect(cn0Colour(50, true)).toBe('#1a9850');
    expect(cn0Colour(55, true)).toBe('#1a9850');
    expect(cn0Colour(45, false)).toBe(UNLOCKED);
  });

  it('groups satellites by constellation and number', () => {
    const s = (system: string, sv: number): SkySat => ({ system, sv, azimuth_deg: 0, elevation_deg: 10, cn0_dbhz: 30, locked: true });
    const g = skyGroups([s('GALILEO', 3), s('GPS', 10), s('GPS', 2)]);
    expect(g.map((x) => x.system)).toEqual(['GPS', 'GALILEO']);
    expect(g[0].sats.map((x) => x.sv)).toEqual([2, 10]);
    expect(satLabel(s('GPS', 2))).toBe('G02');
    expect(satLabel(s('BEIDOU', 21))).toBe('C21');
  });
});
