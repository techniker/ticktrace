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
    expect(h).toContain('data-testid="last-seen">1 min ago · <span>2026-11-24 11:58:56 UTC</span><');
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
    expect(h).toContain('SyncMon Alert occurs.');
    expect(h).not.toContain('current pending alarms');
    expect(withList([], 'current pending alarms: ')).toMatch(/data-testid="alarms">(\s|<!--[^>]*-->)*none(\s|<!--[^>]*-->)*</);
    // Not understood by the API: the device's text as it is.
    expect(withList(null, 'garbled')).toMatch(/data-testid="alarms">(\s|<!--[^>]*-->)*garbled(\s|<!--[^>]*-->)*</);
    // A description that only repeats the name is not rendered.
    const rep = withList([{ id: 85, name: 'Alarm 85', description: 'Alarm 85' }], 'current pending alarms: 85');
    expect(rep).toContain('85 · Alarm 85');
    expect(rep).not.toContain('alarm-desc');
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
    expect(h).toContain('data-testid="clients">42<');
    expect(h).toContain('data-testid="reqrate">12.5 req/s<');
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
    expect(h).toContain('S123');
    expect(h).toContain('fw9');
    expect(h).toContain('data-testid="rc-position"');
  });

  it('MEINBERG-OS system reference: source, accuracy in ns, raw variance, sync state', () => {
    const h = html(
      data({
        snmp: {
          ...snmp({
            profile: 'mbgos',
            ntp: { state: 'sync', refclock_offset_ns: -3000, refclock_index: 1 },
            sysref: { master_ref: 'GNSS1 (CLK1)', accuracy_ns: 6, variance: 13563, sys_sync: 'synchronized' },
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
    expect(h).toContain('data-testid="sysref-accuracy">6 ns<');
    expect(h).toContain('data-testid="sysref-variance">13563<');
    expect(h).toContain('data-testid="sysref-sync">synchronized<');
    expect(h).toContain('data-testid="psu">1 Power OK, 2 Power OK<');
    expect(h).toContain('data-testid="links">lan0 up, lan1 down<');
    expect(h).toContain('data-testid="load-avg">0.18 0.19 0.23<');
    expect(h).toContain('data-testid="load-detail">0.18 / 0.19 / 0.23<');
    expect(h).toContain('data-testid="cpu-load">11 %, 12 %<');
    expect(h).toContain('data-testid="refclock-offset">−3 µs<');
    // A LANTIME snapshot has none of these rows; its links keep their index.
    const lt = html(data({ snmp: snmp({ links: [{ index: 1, state: 'up' }] }) }));
    expect(lt).not.toContain('sysref-');
    expect(lt).not.toContain('load-');
    expect(lt).not.toContain('cpu-load');
    expect(lt).toContain('data-testid="links">1 up<');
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
    expect(h).toContain('data-testid="ptp-port-state">disabled<');
    expect(h).toContain('data-testid="ptp-class">6<');
    expect(h).toContain('data-testid="ptp-accuracy">within 100 ns<');
    expect(h).toContain('data-testid="ptp-utc">37 s<');
    expect(h).toContain('data-testid="ptp-traceable">time yes · frequency yes<');
    expect(h).toContain('data-testid="ptp-source">GNSS (GPS)<');
    expect(h).toContain('data-testid="ptp-slaves">0<');
    expect(h).not.toContain('ptp-clock-id');
    const shown = html(mk([{ ...ptp, clock_identity: '00:00:5e:ff:fe:00:53:01', utc_offset_valid: 'no' }]));
    expect(shown).toContain('data-testid="ptp-clock-id">00:00:5e:ff:fe:00:53:01<');
    expect(shown).toContain('data-testid="ptp-utc">37 s (not valid)<');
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
