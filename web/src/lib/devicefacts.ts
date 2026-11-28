// The device facts of a server (SNMP snapshot and meinbergOS API), in one
// fixed order, for the dashboard card's chips and the server page's device
// status grid: first the states (refclock, NTP, PTP per port, clock,
// antenna, power), then the alarm count, then the metrics (satellites,
// refclock offset, requests, clients, load, quality, CPU). Each fact has a
// chip form ("NTP synchronized", "sats 9/12") and a row form for the grid
// ("NTP" | "synchronized").
import type { CardData, DeviceApi, Snmp } from './api';
import { familyLabel, ptpTone, sortByT, syncTone } from './card';
import { antennaTone, clockTone, freshApi, num, psuTone, satSystems } from './deviceapi';
import { formatCount, formatDurationS, formatExactNs } from './format';
import type { Tone } from './status';

export interface Fact {
  /** Unique within one server. */
  key: string;
  /** ok / warn / bad / none for states; null for metrics. */
  tone: Tone | null;
  /** Chip: muted key (metrics) and text. */
  chipKey?: string;
  chipText: string;
  /** Grid row: label and value. */
  label: string;
  value: string;
  title?: string;
  /** Test id of the chip (card) or the row (server page). */
  testid?: string;
  /** Test id of the value inside the chip or row. */
  valueTestid?: string;
  /** Meter fill, 0–100 (satellites used of in view). */
  meter?: number;
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;
const pct = (a: number, b: number) => Math.min(100, (100 * a) / b);

export interface DeviceFacts {
  states: Fact[];
  metrics: Fact[];
}

/** The device facts of a card's data; empty without device data (or with stale API data only). */
export function deviceFacts(data: CardData | null): DeviceFacts {
  const states: Fact[] = [];
  const metrics: Fact[] = [];
  const snmp: Snmp | null = data?.snmp ?? null;
  const snap = snmp?.snapshot ?? null;
  const api: DeviceApi | null = freshApi(data?.deviceApi);
  const asnap = api?.snapshot ?? null;

  if (snap) {
    for (const rc of snap.refclocks ?? []) {
      if (rc.state || rc.substate) {
        const fam = familyLabel(rc.active_family || rc.family);
        const st = `${rc.state ?? '—'}${rc.substate ? ` · ${rc.substate}` : ''}`;
        states.push({
          key: `rc-${rc.index}`,
          tone: syncTone(rc.state),
          chipText: `${fam} ${st}`,
          label: (snap.refclocks ?? []).length > 1 ? `Refclock ${rc.index}` : 'Refclock',
          value: `${fam} ${st}`,
          title: `refclock ${rc.index}: state · substate`,
          testid: 'rc-state',
        });
      }
    }
    if (snap.ntp.state) {
      states.push({
        key: 'ntp',
        tone: syncTone(snap.ntp.state),
        chipText: `NTP ${snap.ntp.state}`,
        label: 'NTP',
        value: snap.ntp.state,
        title: 'NTP state as the device reports it',
        testid: 'ntp-state',
      });
    }
    for (const p of snap.ptp ?? []) {
      const st = p.running === 'yes' ? (p.port_state ?? '—') : 'not running';
      const name = `PTP${p.interface ? ` ${p.interface}` : ` ${p.index}`}`;
      states.push({
        key: `ptp-${p.index}`,
        tone: ptpTone(p.port_state),
        chipText: `PTP${p.interface ? ` ${p.interface}` : ''} ${st}`,
        label: name,
        value: st,
        title: `PTP instance ${p.index}: port state`,
        testid: 'ptp-state',
      });
    }
  }
  const arcv = asnap?.receiver ?? null;
  if (arcv?.clock_state) {
    states.push({
      key: 'api-clock',
      tone: clockTone(arcv.clock_state),
      chipText: `clock ${arcv.clock_state}`,
      label: 'Clock',
      value: `${arcv.clock_state}${arcv.master_ref ? ` · ${arcv.master_ref}` : ''}`,
      title: 'clock state as the device reports it (API)',
      testid: 'api-clock',
    });
  }
  const ant = asnap?.antenna ?? null;
  if (ant) {
    const d = ant.details?.[0];
    const t = d?.temp_c !== undefined ? ` · ${num(d.temp_c)} °C` : '';
    states.push({
      key: 'api-antenna',
      tone: antennaTone(ant.status),
      chipText: `antenna ${ant.status || '—'}${t}`,
      label: 'Antenna',
      value: `${ant.status || '—'}${t}`,
      title: 'GNSS antenna (API)',
      testid: 'api-antenna',
    });
  }
  const sys = asnap?.system ?? null;
  if (sys?.power_supplies && sys.power_supplies.length > 0) {
    const ok = sys.power_supplies.filter((p) => /ok/i.test(p.state)).length;
    states.push({
      key: 'api-psu',
      tone: psuTone(sys.power_supplies, sys.psu_failed),
      chipText: `PSU ${ok}/${sys.power_supplies.length} OK`,
      label: 'Power',
      value: `${ok}/${sys.power_supplies.length} OK`,
      title: 'power supplies (API)',
      testid: 'api-psu',
    });
  }
  const alarms = Array.isArray(snmp?.alarm_list) ? snmp.alarm_list : null;
  if (alarms && alarms.length > 0) {
    states.push({
      key: 'alarms',
      tone: 'warn',
      chipText: plural(alarms.length, 'alarm', 'alarms'),
      label: 'Alarms',
      value: `${alarms.length} (${alarms.map((a) => `${a.id} ${a.name}`).join(', ')})`,
      testid: 'alarm-count',
    });
  }

  if (snap) {
    for (const rc of snap.refclocks ?? []) {
      if (rc.sats_good !== undefined || rc.sats_in_view !== undefined) {
        const m = rc.sats_good !== undefined && rc.sats_in_view ? pct(rc.sats_good, rc.sats_in_view) : undefined;
        metrics.push({
          key: `sats-${rc.index}`,
          tone: null,
          chipKey: 'sats',
          chipText: `${rc.sats_good ?? '—'}/${rc.sats_in_view ?? '—'}`,
          label: 'Sats good / in view',
          value: `${rc.sats_good ?? '—'} / ${rc.sats_in_view ?? '—'}`,
          title: `satellites: good / in view (refclock ${rc.index})`,
          testid: 'rc-sats',
          meter: m,
        });
      }
    }
    if (snap.ntp.refclock_offset_ns !== undefined) {
      const v = formatExactNs(snap.ntp.refclock_offset_ns);
      metrics.push({
        key: 'refclock-offset',
        tone: null,
        chipKey: 'refclock',
        chipText: v,
        label: 'Refclock offset',
        value: v,
        title: 'refclock offset as the device reports it',
        valueTestid: 'refclock-offset',
      });
    }
  }
  const rates = data?.reqrate ? sortByT(data.reqrate.rates) : [];
  const lastRate = rates.length > 0 ? rates[rates.length - 1] : null;
  if (lastRate) {
    const v = `${formatCount(lastRate.rate)} req/s`;
    metrics.push({
      key: 'reqrate',
      tone: null,
      chipText: v,
      label: 'Requests',
      value: v,
      title: `NTP requests per second, over ${formatDurationS(lastRate.window_s)}`,
      valueTestid: 'reqrate',
    });
  }
  if (snap?.clients !== undefined) {
    metrics.push({
      key: 'clients',
      tone: null,
      chipKey: 'clients',
      chipText: String(snap.clients),
      label: 'Clients',
      value: String(snap.clients),
      valueTestid: 'clients',
    });
  }
  if (snap?.load_avg && snap.load_avg.length > 0) {
    const v = snap.load_avg.join(' / ');
    metrics.push({
      key: 'load',
      tone: null,
      chipKey: 'load',
      chipText: v,
      label: 'Load',
      value: v,
      title: 'load average over 1, 5 and 15 minutes, as the device reports it',
      valueTestid: 'load-avg',
    });
  }
  const sats = arcv?.satellites;
  if (sats && (sats.total_used !== undefined || sats.total_in_view !== undefined)) {
    const n = satSystems(asnap).length;
    const base = `${sats.total_used ?? '—'}/${sats.total_in_view ?? '—'}`;
    metrics.push({
      key: 'api-sats',
      tone: null,
      chipKey: 'GNSS',
      chipText: n > 0 ? `${base} · ${n} const.` : base,
      label: 'GNSS used / in view',
      value: `${base}${n > 0 ? ` · ${plural(n, 'constellation', 'constellations')}` : ''}`,
      title: 'satellites used / in view, all constellations (API)',
      testid: 'api-sats',
      meter: sats.total_used !== undefined && sats.total_in_view ? pct(sats.total_used, sats.total_in_view) : undefined,
    });
  }
  if (arcv?.estimated_quality) {
    metrics.push({
      key: 'api-quality',
      tone: null,
      chipKey: 'quality',
      chipText: arcv.estimated_quality,
      label: 'Estimated quality',
      value: arcv.estimated_quality,
      title: 'estimated time quality as the device reports it (API)',
      valueTestid: 'api-quality',
    });
  }
  if (sys && (sys.cpu_pct !== undefined || sys.ram_pct !== undefined)) {
    const v = `CPU ${sys.cpu_pct !== undefined ? `${num(sys.cpu_pct, 0)} %` : '—'} · RAM ${sys.ram_pct !== undefined ? `${num(sys.ram_pct, 0)} %` : '—'}`;
    metrics.push({
      key: 'api-cpu',
      tone: null,
      chipText: v,
      label: 'CPU / RAM',
      value: v,
      title: 'CPU and RAM use (API)',
      valueTestid: 'api-cpu',
    });
  }
  return { states, metrics };
}

/** How many metric chips the dashboard card shows; the rest go to its device section. */
export const CARD_METRIC_CHIPS = 3;
