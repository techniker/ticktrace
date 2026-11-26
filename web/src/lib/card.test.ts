import { describe, expect, it } from 'vitest';
import type { Comparison, ServerInfo } from './api';
import { alarmDescShown, familyLabel, latestDelta, ptpAccuracyText, ptpSourceText, ptpTone, sortByT, syncTone } from './card';

const server = (over: Partial<ServerInfo> = {}): ServerInfo => ({
  id: 1,
  label: 'A',
  is_reference: false,
  interval_s: 64,
  state: 'active',
  snmp: false,
  ...over,
});

const cmp = (points: Comparison['points'], mode: Comparison['mode'] = 'reference'): Comparison => ({
  mode,
  label: mode === 'reference' ? 'reference server' : 'ensemble median',
  points,
});

const pt = (t: string, d: number | null, u: number | null, reason = '') => ({
  t_ns: t,
  delta_ns: d,
  u_ns: u,
  reason,
  members: 2,
  ref_server_id: 2,
});

describe('Δ line', () => {
  it('shows the newest Δ ± u with the mode label', () => {
    const l = latestDelta(server(), cmp([pt('2000000000000000000', 5000, 900), pt('1000000000000000000', 1, 1)]));
    expect(l.text).toBe('Δ +5.00 ± 0.90 µs');
    expect(l.mode).toBe('vs reference server');
  });

  it('ensemble mode carries its own label', () => {
    expect(latestDelta(server(), cmp([pt('1', -42, 15)], 'ensemble')).mode).toBe(
      'vs ensemble median',
    );
  });

  it('a gap reason is shown instead of a number', () => {
    expect(latestDelta(server(), cmp([pt('1', null, null, 'reference_unavailable')])).text).toBe(
      'Δ — reference unavailable',
    );
  });

  it('the reference server has no Δ against itself', () => {
    expect(latestDelta(server({ is_reference: true }), cmp([])).text).toBe('Δ — this is the reference server');
    expect(latestDelta(server({ is_reference: true }), cmp([pt('1', 3, 2)], 'ensemble')).text).toBe(
      'Δ +3 ± 2 ns',
    );
  });

  it('no points and no response', () => {
    expect(latestDelta(server(), cmp([])).text).toBe('Δ — no comparison in the last hour');
    expect(latestDelta(server(), null).text).toBe('Δ — comparison unavailable');
  });
});

describe('helpers', () => {
  it('sorts by exact nanosecond strings', () => {
    const xs = sortByT([{ t_ns: '1800000000000000002' }, { t_ns: '1800000000000000001' }]);
    expect(xs.map((x) => x.t_ns)).toEqual(['1800000000000000001', '1800000000000000002']);
  });

  it('family labels', () => {
    expect(familyLabel('gps')).toBe('GPS');
    expect(familyLabel('longwave')).toBe('long-wave');
    expect(familyLabel('new')).toBe('new');
  });
});

describe('device helpers', () => {
  it('sync tone follows the state text', () => {
    expect(syncTone('synchronized')).toBe('ok');
    expect(syncTone('notSynchronized')).toBe('bad');
    expect(syncTone('notAvailable')).toBe('none');
    // MEINBERG-OS labels: NTP "sync", receiver "normalOperation".
    expect(syncTone('sync')).toBe('ok');
    expect(syncTone('normalOperation')).toBe('ok');
    expect(syncTone('notSync')).toBe('bad');
    expect(syncTone('antennaDisconnected')).toBe('bad');
    expect(syncTone(undefined)).toBe('none');
  });

  it('an alarm description equal to the name is not shown', () => {
    expect(alarmDescShown('External event 25', 'Reserved in the MIB for external events.')).toBe(true);
    expect(alarmDescShown('Alarm 85', 'Alarm 85.')).toBe(false);
    expect(alarmDescShown('Alarm 85', '')).toBe(false);
  });
});

describe('PTP helpers', () => {
  it('IEEE 1588 accuracy and time source as text; unknown labels verbatim', () => {
    expect(ptpAccuracyText('accurateTo100ns')).toBe('within 100 ns');
    expect(ptpAccuracyText('accurateTo2to5ms')).toBe('within 2.5 ms');
    expect(ptpAccuracyText('accurateToGT10s')).toBe('more than 10 s');
    expect(ptpAccuracyText('unknown (77)')).toBe('unknown (77)');
    expect(ptpSourceText('gps')).toBe('GNSS (GPS)');
    expect(ptpSourceText('internalOscillator')).toBe('internal oscillator');
    expect(ptpSourceText('unknown (1)')).toBe('unknown (1)');
    expect(ptpTone('slave')).toBe('ok');
    expect(ptpTone('faulty')).toBe('bad');
    expect(ptpTone('disabled')).toBe('none');
  });
});
