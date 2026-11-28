// Server-side render of the server page's device panel parts: the status
// grid facts (devicefacts.ts) and the Refclock / PTP / System blocks.
import { render } from 'svelte/server';
import { describe, expect, it } from 'vitest';
import type { CardData, Snmp } from '../api';
import { apiFixture } from '../apifixture.test-data';
import { deviceFacts } from '../devicefacts';
import DeviceDetails from './DeviceDetails.svelte';
import DeviceStatus from './DeviceStatus.svelte';

const NOW = Date.UTC(2026, 10, 24, 12, 0, 0);
const ns = (ms: number) => (BigInt(ms) * 1_000_000n).toString();

const snmp = (over: Partial<Snmp['snapshot']> = {}, rest: Partial<Snmp> = {}): Snmp => ({
  t_ns: ns(NOW - 30_000),
  age_s: 30,
  profile: 'ltng',
  untested: false,
  poll_interval_s: 60,
  snapshot: {
    profile: 'ltng',
    device: {},
    refclocks: [{ index: 1, family: 'pzf', active_family: 'pzf', model: 'PZF180', pzf_correlation_pct: 97 }],
    ntp: { refclock_offset_ns: 1500 },
    temp_c: 41,
    ...over,
  },
  ...rest,
});

const data = (over: Partial<CardData> = {}): CardData => ({
  samples: [],
  status: null,
  comparison: null,
  snmp: null,
  reqrate: null,
  refclockOffset: null,
  failed: [],
  ...over,
});

const plain = (h: string) => h.replace(/ (class|title)="[^"]*"/g, '').replace(/<!--[^>]*-->/g, '');
const details = (d: CardData) => plain(render(DeviceDetails, { props: { data: d } }).body);
const grid = (d: CardData) => {
  const f = deviceFacts(d);
  return plain(render(DeviceStatus, { props: { facts: [...f.states, ...f.metrics] } }).body);
};

describe('DeviceDetails', () => {
  it('shows what the snapshot has, and nothing that is absent', () => {
    const h = details(data({ snmp: snmp() }));
    expect(h).toContain('PZF180');
    expect(h).toContain('97 %');
    expect(h).toContain('data-testid="temp">41 °C<');
    expect(h).not.toContain('serial');
    expect(h).not.toContain('rc-position');
    expect(h).not.toContain('col-ptp');
  });

  it('identifiers and position appear only when the API sends them', () => {
    const h = details(
      data({
        snmp: snmp({
          device: { serial: 'S123', firmware: 'fw9' },
          refclocks: [{ index: 1, family: 'gps', active_family: 'gps', position: { latitude: '1 N', longitude: '2 E', altitude_m: 5 } }],
        }),
      }),
    );
    expect(h).toContain('data-testid="id-serial">S123<');
    expect(h).toContain('data-testid="id-firmware">fw9<');
    expect(h).toContain('data-testid="rc-position"');
  });

  it('MEINBERG-OS system reference with raw values marked, power and links as chips, CPU load', () => {
    const d = data({
      snmp: snmp(
        {
          profile: 'mbgos',
          ntp: { state: 'sync', refclock_offset_ns: -3000, refclock_index: 1 },
          sysref: { master_ref: 'GNSS1 (CLK1)', accuracy: 6, variance: 13563, sys_sync: 'synchronized' },
          psu: [
            { index: 1, status: 'Power OK' },
            { index: 2, status: 'Power OK' },
          ],
          links: [
            { index: 3, name: 'lan0', state: 'up' },
            { index: 4, name: 'lan1', state: 'down' },
          ],
          load_avg: ['0.18', '0.19', '0.23'],
          cpu_load_pct: [11, 12],
        },
        { profile: 'mbgos' },
      ),
    });
    const h = details(d);
    expect(h).toContain('data-testid="sysref-ref">GNSS1 (CLK1)<');
    expect(h).toContain('data-testid="sysref-accuracy">6<');
    expect(h).toContain('data-testid="sysref-variance">13563<');
    expect(h).toMatch(/sysref-variance">13563<\/span> <span>raw</);
    expect(h).toContain('data-testid="sysref-sync">synchronized<');
    expect(h).toContain('data-testid="cpu-load">11 %, 12 %<');
    expect(h.replace(/<[^>]+>/g, '').replace(/\s+/g, ' ')).toContain('1 Power OK, 2 Power OK');
    expect(h.replace(/<[^>]+>/g, '').replace(/\s+/g, ' ')).toContain('lan0 up, lan1 down');
    const g = grid(d);
    expect(g).toContain('data-testid="load-avg">0.18 / 0.19 / 0.23<');
    expect(g).toContain('data-testid="refclock-offset">−3 µs<');
  });

  it('MEINBERG-OS PTP: one block per instance; identities only when sent', () => {
    const ptp = {
      index: 1,
      running: 'yes',
      interface: 'lan2:0',
      port_state: 'disabled',
      clock_class: 6,
      clock_accuracy: 'accurateTo100ns',
      utc_offset_s: 37,
      utc_offset_valid: 'yes',
      time_traceable: 'yes',
      frequency_traceable: 'yes',
      time_source: 'gps',
      unicast_slaves: 0,
    };
    const mk = (p: object[]) => data({ snmp: snmp({ profile: 'mbgos', ptp: p as never }, { profile: 'mbgos' }) });
    const h = details(mk([ptp, { index: 2, running: 'no', interface: 'lan3:0' }]));
    expect(h).toContain('data-testid="ptp-1"');
    expect(h).toContain('data-testid="ptp-2"');
    expect(h).toContain('data-testid="ptp-port-state">disabled<');
    expect(h).toContain('data-testid="ptp-class">6<');
    expect(h).toContain('data-testid="ptp-accuracy">within 100 ns<');
    expect(h).toContain('data-testid="ptp-utc">37 s<');
    expect(h).toContain('data-testid="ptp-traceable">time yes · frequency yes<');
    expect(h).toContain('data-testid="ptp-source">GNSS (GPS)<');
    expect(h).toContain('data-testid="ptp-slaves">0<');
    expect(h).not.toContain('ptp-clock-id');
    const shown = details(mk([{ ...ptp, clock_identity: '00:00:5e:ff:fe:00:53:01', utc_offset_valid: 'no' }]));
    expect(shown).toContain('data-testid="ptp-clock-id">00:00:5e:ff:fe:00:53:01<');
    expect(shown).toContain('data-testid="ptp-utc">37 s (not valid)<');
    const g = grid(mk([ptp, { index: 2, running: 'no', interface: 'lan3:0' }]));
    expect(g).toMatch(/PTP lan2:0<\/dt>.*disabled/s);
    expect(g).toMatch(/PTP lan3:0<\/dt>.*not running/s);
  });

  it('pending alarms with their MIB descriptions; none when the list is empty', () => {
    const withList = (alarm_list: Snmp['alarm_list'], alarms = 'current pending alarms: 25,79') =>
      details(data({ snmp: snmp({ alarms }, { alarm_list }) }));
    const h = withList([{ id: 79, name: 'SyncMon alert', description: 'SyncMon Alert occurs.' }]);
    expect(h).toContain('79 · SyncMon alert');
    expect(h).toContain('SyncMon Alert occurs.');
    expect(withList([], 'current pending alarms: ')).toMatch(/data-testid="alarms">\s*none\s*</);
    expect(withList(null, 'garbled')).toMatch(/data-testid="alarms">\s*garbled\s*</);
    const rep = withList([{ id: 85, name: 'Alarm 85', description: 'Alarm 85' }], 'current pending alarms: 85');
    expect(rep).not.toContain('Alarm 85</span> <span');
  });

  it('untested profiles are flagged', () => {
    expect(details(data({ snmp: { ...snmp(), untested: true } }))).toContain('not been verified against hardware');
  });

  it('device API system: model, CPU, power, firmware and serial when served', () => {
    const h = details(data({ deviceApi: apiFixture(NOW) }));
    expect(h).toContain('data-testid="api-sys-model">microSync TRX200<');
    expect(h).toContain('data-testid="api-cpu-detail">');
    expect(h.replace(/<[^>]+>/g, '').replace(/\s+/g, ' ')).toContain('1 Power OK, 2 Power OK');
    expect(h).not.toContain('api-firmware');
    const ids = details(data({ deviceApi: apiFixture(NOW, { identifiers: { receiver_firmware: '1.36', system_serial: 'SYS-1' } }) }));
    expect(ids).toContain('data-testid="api-firmware">1.36<');
    expect(ids).toContain('data-testid="api-serial">SYS-1<');
    // Stale API data is left out.
    expect(details(data({ deviceApi: { ...apiFixture(NOW), stale: true } }))).not.toContain('api-sys-model');
  });
});
