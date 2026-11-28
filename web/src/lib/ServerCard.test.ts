// Server-side render of the card: checks which fields appear for a given API
// response, without a browser. Graphs are drawn on mount only, so the
// sparklines render as their (empty) containers here.
import { render } from 'svelte/server';
import { describe, expect, it } from 'vitest';
import type { CardData, ServerInfo, Snmp, Status } from './api';
import ServerCard from './ServerCard.svelte';
import StatusBadge from './StatusBadge.svelte';

const NOW = Date.UTC(2026, 10, 24, 12, 0, 0);
const ns = (ms: number) => (BigInt(ms) * 1_000_000n).toString();

const server: ServerInfo = {
  id: 7,
  label: 'Lab <GPS>',
  is_reference: false,
  interval_s: 64,
  state: 'active',
  snmp: true,
};

const status: Status = {
  state: 'outside_limit',
  reason: 'δ above limit',
  since_ns: ns(NOW - 3600_000),
  as_of_ns: ns(NOW - 10_000),
  stale: false,
  within_uncertainty_of_limit: [],
  limit_basis: '',
  timeline: [],
};

const sample = (msAgo: number, offset: number) => ({
  t_ns: ns(NOW - msAgo),
  offset_ns: offset,
  delay_ns: 2_000_000,
  uncertainty_ns: 1_000_000,
  root_delay_ns: 0,
  root_disp_ns: 10_000,
  stratum: 1,
  li: 0,
  refid: 'PPS',
  refid_meaning: 'Generic pulse-per-second',
  unsync: false,
});

const snmp = (over: Partial<Snmp['snapshot']> = {}): Snmp => ({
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
});

const data = (over: Partial<CardData> = {}): CardData => ({
  samples: [sample(128_000, 1000), sample(64_000, 2_345_678)],
  status,
  comparison: { mode: 'reference', label: 'reference server', points: [] },
  snmp: null,
  reqrate: null,
  refclockOffset: null,
  failed: [],
  ...over,
});

/** Rendered body without class and title attributes, so field checks read plainly. */
const plain = (h: string) => h.replace(/ (class|title)="[^"]*"/g, '');
/** The text of the element with the test id (tags and comments dropped, spaces collapsed). */
const text = (h: string, id: string) => {
  const i = h.indexOf(`data-testid="${id}"`);
  const open = h.lastIndexOf('<', i);
  const tag = /^<(\w+)/.exec(h.slice(open))![1];
  let depth = 0;
  const re = new RegExp(`<(/?)${tag}\\b[^>]*>`, 'g');
  re.lastIndex = open;
  let m: RegExpExecArray | null;
  let end = h.length;
  while ((m = re.exec(h))) {
    depth += m[1] ? -1 : 1;
    if (depth === 0) {
      end = m.index;
      break;
    }
  }
  return h
    .slice(h.indexOf('>', i) + 1, end)
    .replace(/<!--[^>]*-->/g, '')
    .replace(/<[^>]+>/g, '')
    .replace(/\s+/g, ' ')
    .trim();
};

const html = (d: CardData | null, s: ServerInfo = server) =>
  plain(render(ServerCard, { props: { server: s, data: d, now: NOW, startOpen: true } }).body);

describe('ServerCard', () => {
  it('shows the newest sample with θ ± u and the protocol fields', () => {
    const h = html(data());
    // θ = 2 345 678 ns shows as 2.3 ms; u = 1 ms is padded by the 45 678 ns
    // that moved θ, so the shown interval contains the measured one.
    expect(h).toContain('data-testid="theta">+2.3 ± 1.1 ms<');
    expect(h).toContain('data-testid="delay">2.00 ms<');
    expect(h).toContain('data-testid="refid">PPS — Generic pulse-per-second<');
    expect(h).toContain('data-testid="last-seen">1 min ago<');
    expect(h).toContain('data-testid="card-details"');
    expect(h).toContain('data-testid="spark-theta"');
    expect(h).toContain('Lab &lt;GPS>'); // text is escaped
  });

  it('labels the policy state', () => {
    expect(html(data())).toContain('outside operator limit (policy)');
  });

  it('no SNMP block without a snapshot', () => {
    expect(html(data())).not.toContain('data-testid="snmp"');
  });

  it('SNMP block shows what the snapshot has, and nothing that is absent', () => {
    const h = html(data({ snmp: snmp() }));
    expect(h).toContain('data-testid="snmp"');
    expect(h).toContain('PZF');
    expect(h).toContain('PZF180');
    expect(h).toContain('97 %');
    expect(h).toContain('data-testid="refclock-offset">+1.5 µs<');
    expect(h).toContain('data-testid="temp">41 °C<');
    expect(h).not.toContain('serial');
    expect(h).not.toContain('rc-position');
    expect(h).not.toContain('data-testid="rc-sats"');
  });

  it('pending alarms are listed with their MIB descriptions; none when the list is empty', () => {
    const withList = (alarm_list: Snmp['alarm_list'], alarms = 'current pending alarms: 25,79') =>
      html(data({ snmp: { ...snmp({ alarms }), alarm_list } }));
    const h = withList([
      { id: 25, name: 'External event 25', description: 'Reserved in the MIB for external events.' },
      { id: 79, name: 'SyncMon alert', description: 'SyncMon Alert occurs.' },
    ]);
    expect(h).toContain('25 · External event 25');
    expect(h).toContain('79 · SyncMon alert');
    expect(h).not.toContain('current pending alarms');
    expect(withList([], 'current pending alarms: ')).toMatch(/data-testid="alarms">(\s|<!--[^>]*-->)*none(\s|<!--[^>]*-->)*</);
    // Not understood by the API: the device's text as it is.
    expect(withList(null, 'garbled')).toMatch(/data-testid="alarms">(\s|<!--[^>]*-->)*garbled(\s|<!--[^>]*-->)*</);
    // A description that only repeats the name is not rendered.
    const rep = withList([{ id: 85, name: 'Alarm 85', description: 'Alarm 85' }], 'current pending alarms: 85');
    expect(rep).toContain('85 · Alarm 85');
    expect(rep).toContain('data-testid="alarm-count"');
  });

  it('device status chips are in the compact card; the full block is collapsed', () => {
    const raw = render(ServerCard, {
      props: {
        server,
        now: NOW,
        data: data({
          snmp: snmp({
            refclocks: [
              { index: 1, family: 'gps', active_family: 'gps', state: 'synchronized', substate: 'gpsSync', sats_good: 9, sats_in_view: 12 },
            ],
            ntp: { state: 'notSynchronized', refclock_offset_ns: -3000 },
            clients: 42,
          }),
          reqrate: { average_over_s: 60, rates: [{ t_ns: ns(NOW - 60_000), rate: 12.5, window_s: 60 }] },
        }),
      },
    }).body;
    const h = plain(raw);
    expect(h).toMatch(/data-testid="rc-state"[^>]*>.*GPS synchronized · gpsSync/s);
    expect(raw).toMatch(/class="chip tone-ok[^"]*" data-testid="rc-state"/);
    expect(raw).toMatch(/class="chip tone-bad[^"]*" data-testid="ntp-state"/);
    expect(h).toMatch(/data-testid="rc-sats"[^>]*>.*9\/12/s);
    expect(h).toContain('data-testid="refclock-offset">−3 µs<');
    expect(h).toContain('data-testid="reqrate">12.5 req/s<');
    // At most three metric chips: the fourth (clients) is in the device section, a "+1" chip says so.
    expect(h).not.toContain('data-testid="clients"');
    expect(h).toMatch(/>\+1<\/a>/);
    expect(h).toMatch(/<button[^>]*data-testid="device-toggle"[^>]*aria-expanded="false"/s);
    expect(h).not.toContain('data-testid="temp"');
    // Charts of the device block are built only when it is open.
    expect(h).not.toContain('spark-reqrate');
  });

    it('identifiers and position appear only when the API sends them', () => {
    const h = html(
      data({
        snmp: snmp({
          device: { serial: 'S123', firmware: 'fw9' },
          refclocks: [
            {
              index: 1,
              family: 'gps',
              active_family: 'gps',
              position: { latitude: '1 N', longitude: '2 E', altitude_m: 5 },
            },
          ],
        }),
      }),
    );
    // The card is a summary: identifiers and position are on the server page (DeviceDetails).
    expect(h).toContain('data-testid="refclock-1"');
    expect(h).not.toContain('S123');
  });

  it('MEINBERG-OS system reference: source, accuracy in ns, raw variance, sync state', () => {
    const h = html(
      data({
        snmp: {
          ...snmp({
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
          }),
          profile: 'mbgos',
        },
      }),
    );
    expect(h).toContain('data-testid="sysref-ref">GNSS1 (CLK1)<');
    expect(h).toContain('data-testid="sysref-sync">synchronized<');
    expect(text(h, 'psu')).toBe('1 Power OK, 2 Power OK');
    expect(text(h, 'links')).toBe('lan0 up, lan1 down');
    // Load is the fourth metric: in the open device section, with slashes.
    expect(h).toContain('data-testid="load-avg">0.18 / 0.19 / 0.23<');
    expect(h).toContain('data-testid="refclock-offset">−3 µs<');
    // Raw values and per-CPU load are on the server page only.
    expect(h).not.toContain('sysref-accuracy');
    expect(h).not.toContain('cpu-load');
    // A LANTIME snapshot has none of these rows; its links keep their index.
    const lt = html(data({ snmp: snmp({ links: [{ index: 1, state: 'up' }] }) }));
    expect(lt).not.toContain('sysref-');
    expect(lt).not.toContain('load-');
    expect(text(lt, 'links')).toBe('1 up');
  });

  it('MEINBERG-OS PTP: a chip per instance and the instance fields; identities only when sent', () => {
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
    const mk = (p: object[]) => data({ snmp: { ...snmp({ profile: 'mbgos', ptp: p as never }), profile: 'mbgos' } });
    const h = html(mk([ptp, { index: 2, running: 'no', interface: 'lan3:0' }]));
    expect(h).toMatch(/data-testid="ptp-state"[^>]*>.*PTP lan2:0 disabled/s);
    expect(h).toMatch(/data-testid="ptp-state"[^>]*>.*PTP lan3:0 not running/s);
    // The instance fields are on the server page (DeviceDetails); the card shows class and accuracy.
    expect(h).toContain('class 6 · within 100 ns');
    const master = render(ServerCard, {
      props: { server, now: NOW, data: mk([{ ...ptp, port_state: 'master' }]) },
    }).body;
    expect(master).toMatch(/class="chip tone-ok[^"]*" data-testid="ptp-state"/);
    expect(html(data({ snmp: snmp() }))).not.toContain('ptp-');
  });

  it('untested profiles are flagged', () => {
    expect(html(data({ snmp: { ...snmp(), untested: true } }))).toContain('not been verified against hardware');
  });

  it('says so when there is no sample', () => {
    const h = html(data({ samples: [] }));
    expect(h).toContain('No sample in the last hour.');
    expect(h).not.toContain('unavailable');
  });

  it('a failed samples request is "unavailable", never "no sample"', () => {
    const h = html(data({ samples: null, failed: ['samples'] }));
    expect(h).toContain('data-testid="samples-unavailable"');
    expect(h).not.toContain('No sample in the last hour.');
    expect(h).toContain('Could not be refreshed: samples.');
  });

  it('kept data after a failed refresh is shown with a note', () => {
    const h = html(data({ failed: ['samples', 'snmp'], snmp: snmp() }));
    expect(h).toContain('data-testid="theta"');
    expect(h).toContain('data-testid="snmp"');
    expect(h).toContain('Could not be refreshed: samples, device data (showing the last data received).');
  });

  it('a failed SNMP request without earlier data says unavailable; no snapshot (404) shows nothing', () => {
    expect(html(data({ snmp: null, failed: ['snmp'] }))).toContain('data-testid="snmp-unavailable"');
    const none = html(data({ snmp: null }));
    expect(none).not.toContain('snmp-unavailable');
    expect(none).not.toContain('data-testid="snmp"');
  });

  it('the θ range caption is at the resolution of u, not finer', () => {
    // u = 1 ms → resolution 0.1 ms: 1.000 µs and 2.345678 ms read 0.0 and +2.3 ms
    expect(html(data())).toContain('θ ± u, last hour (UTC): 0.0 to +2.3 ms');
  });
});

describe('StatusBadge', () => {
  const badge = (s: Status | null) => render(StatusBadge, { props: { status: s } }).body;
  
  it('stale marker and within-uncertainty entries are visible text', () => {
    const h = badge({ ...status, state: 'synchronized', stale: true, within_uncertainty_of_limit: ['offset'], limit_basis: 'theta' });
    expect(plain(h)).toContain('data-testid="stale">stale<');
    expect(h).toContain('within uncertainty of limit: |θ|');
    expect(h).toContain('data-state="synchronized"');
    expect(h).toContain('tone-ok');
  });

  it('no status yet', () => {
    expect(badge({ ...status, state: null })).toContain('no status yet');
  });
});

import { apiFixture } from './apifixture.test-data';

describe('ServerCard with device API data', () => {
  const apiServer: ServerInfo = { ...server, snmp: false, device_api: true };

  it('shows the receiver, antenna, satellites and system chips and details', () => {
    const h = html(data({ deviceApi: apiFixture(NOW) }), apiServer);
    expect(h).toContain('data-testid="snmp"');
    expect(h).toContain('Device details (API)');
    expect(h).toContain('data-testid="api-antenna"');
    expect(h).toContain('antenna OK · 1.5 °C');
    expect(h).toContain('data-testid="api-sats"');
    expect(h).toContain('data-testid="api-quality">100 ns<');
    expect(h).toContain('PSU 2/2 OK');
    expect(h).toContain('data-testid="api-cpu">CPU 9 % · RAM 41 %<');
    expect(h).toContain('data-testid="api-opmode">NORMAL OPERATION<');
    // Constellations in the usual order.
    const order = ['api-sys-gps', 'api-sys-glonass', 'api-sys-galileo', 'api-sys-beidou'].map((k) => h.indexOf(k));
    expect(order.every((v, i) => v > 0 && (i === 0 || v > order[i - 1]))).toBe(true);
    expect(h).toContain('data-testid="api-sys-model">microSync TRX200<');
    // No identifiers or position in the response: none shown.
    expect(h).not.toContain('api-firmware');
    expect(h).not.toContain('api-position');
  });

  it('marks a short circuit as bad and omits private groups', () => {
    const f = apiFixture(NOW, { antenna: { status: 'short circuit', short_circuit: true }, system: undefined, receiver: undefined });
    const h = render(ServerCard, { props: { server: apiServer, data: data({ deviceApi: f }), now: NOW, startOpen: true } }).body;
    expect(h).toMatch(/class="chip tone-bad[^"]*"[^>]*data-testid="api-antenna"/);
    expect(h).not.toContain('api-sats');
    expect(h).not.toContain('api-cpu');
  });

  it('warns with a chip while a signal environment event is open', () => {
    const f = { ...apiFixture(NOW), signal_alert: { text: 'C/N0 −8 dB · all signals', title: 'Wideband interference suspected', worst_db: -8, start_ns: '1' } };
    const h = render(ServerCard, { props: { server: apiServer, data: data({ deviceApi: f }), now: NOW, startOpen: true } }).body;
    expect(h).toMatch(/class="chip tone-warn[^"]*"[^>]*data-testid="api-signal-alert"/);
    expect(h).toContain('C/N0 −8 dB · all signals');
    expect(html(data({ deviceApi: apiFixture(NOW) }), apiServer)).not.toContain('api-signal-alert');
  });

  it('leaves stale API data out', () => {
    const h = html(data({ deviceApi: { ...apiFixture(NOW), stale: true } }), apiServer);
    expect(h).not.toContain('data-testid="snmp"');
    expect(h).not.toContain('api-antenna');
  });

  it('SNMP and API together: both sources named, SNMP chips kept', () => {
    const h = html(data({ snmp: snmp(), deviceApi: apiFixture(NOW) }), { ...apiServer, snmp: true });
    expect(h).toContain('Device details (SNMP, ltng · API)');
    expect(h).toContain('data-testid="temp">41 °C<');
    expect(h).toContain('data-testid="api-antenna"');
  });

  it('a failed device API request is reported', () => {
    const h = html(data({ failed: ['device_api'] }), apiServer);
    expect(h).toContain('Could not be refreshed: device API data');
    expect(h).toContain('Device data unavailable');
  });
});
