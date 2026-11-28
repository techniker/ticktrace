// Typed access to the public JSON API (internal/api). Absolute timestamps
// (t_ns) are decimal strings; durations are numbers.

// A public server carries no host or port: its address is private and only
// the admin API serves it.
export interface ServerInfo {
  id: number;
  label: string;
  is_reference: boolean;
  interval_s: number;
  state: string;
  snmp: boolean;
  /** The server has a meinbergOS REST API source (device-api endpoints). */
  device_api?: boolean;
}

export interface Sample {
  t_ns: string;
  offset_ns: number;
  delay_ns: number;
  uncertainty_ns: number;
  root_delay_ns: number;
  root_disp_ns: number;
  stratum: number;
  li: number;
  refid: string;
  refid_meaning: string;
  unsync: boolean;
}

export interface TimelineEntry {
  t_ns: string;
  state: string;
  reason: string;
}

export interface Status {
  state: string | null;
  reason: string;
  since_ns: string | null;
  as_of_ns: string | null;
  stale: boolean;
  within_uncertainty_of_limit: string[];
  limit_basis: string;
  timeline: TimelineEntry[];
}

export interface ComparePoint {
  t_ns: string;
  delta_ns: number | null;
  u_ns: number | null;
  reason: string;
  members: number;
  ref_server_id: number | null;
}

export interface Comparison {
  mode: 'reference' | 'ensemble';
  label: string;
  note?: string;
  points: ComparePoint[];
}

/** One aggregate bucket (exact mean as a decimal string). */
export interface AggPoint {
  bucket_ns: string;
  n: number;
  min_ns: number;
  max_ns: number;
  mean_ns: string;
  /** θ (or Δ) of the minimum-delay (minimum-u) row of the bucket. */
  min_delay_offset_ns: number;
  /** The minimum delay of the bucket; for Δ buckets the minimum u. */
  min_delay_ns: number;
}

export interface CompareAggPoint extends AggPoint {
  ref_server_id: number | null;
}

export interface ComparisonAgg {
  mode: 'reference' | 'ensemble';
  label: string;
  note?: string;
  points: CompareAggPoint[];
}

export interface Matrix {
  mode: 'reference' | 'ensemble';
  servers: number[];
  r: (number | null)[][];
  n: number[][];
}

export interface Refclock {
  index: number;
  model?: string;
  family: string;
  active_family: string;
  usage?: string;
  state?: string;
  substate?: string;
  sats_good?: number;
  sats_in_view?: number;
  pzf_correlation_pct?: number;
  field_strength_pct?: number;
  tdop?: string;
  pdop?: string;
  gps_utc_offset_s?: number;
  leap_second_date?: string;
  leap_announced?: string;
  position?: { latitude?: string; longitude?: string; altitude_m?: number; text?: string };
}

export interface Snapshot {
  profile: string;
  device: { model?: string; firmware?: string; serial?: string; sys_descr?: string };
  untested?: boolean;
  refclocks?: Refclock[];
  ntp: {
    state?: string;
    stratum?: number;
    refclock_name?: string;
    refclock_offset_ns?: number;
    version?: string;
    /** The MEINBERG-OS refclock table row of the offset (its metric index). */
    refclock_index?: number;
  };
  clients?: number;
  todays_clients?: number;
  psu?: { index: number; status: string }[];
  temp_c?: number;
  /** name: the interface name (MEINBERG-OS, IF-MIB physical ports). */
  links?: { index: number; name?: string; state: string }[];
  alarms?: string;
  /** MEINBERG-OS global system reference state; accuracy and variance only with a master reference. */
  sysref?: { master_ref?: string; accuracy?: number; variance?: number; sys_sync?: string };
  /** MEINBERG-OS PTP instances; identities only when the target shows identifiers. */
  ptp?: PtpInstance[];
  /** 1, 5 and 15 minute load average as the device reports it (MEINBERG-OS host agent). */
  load_avg?: string[];
  /** Per-processor load over the last minute, percent (MEINBERG-OS host agent). */
  cpu_load_pct?: number[];
}

/** A PTP instance; only running and interface while it is not running. Labels are the MIB's. */
export interface PtpInstance {
  index: number;
  running: string;
  interface?: string;
  port_state?: string;
  clock_class?: number;
  clock_accuracy?: string;
  utc_offset_s?: number;
  utc_offset_valid?: string;
  time_traceable?: string;
  frequency_traceable?: string;
  time_source?: string;
  unicast_slaves?: number;
  clock_identity?: string;
  port_identity?: string;
  gm_clock_identity?: string;
  parent_port_identity?: string;
}

export interface Snmp {
  t_ns: string;
  age_s: number;
  profile: string;
  untested: boolean;
  /** The target's SNMP poll interval (s). */
  poll_interval_s: number;
  snapshot: Snapshot;
  /**
   * snapshot.alarms parsed into LANTIME-NG notification numbers with their
   * MIB name and description; null when the text is absent or not understood.
   */
  alarm_list?: Alarm[] | null;
}

/** One satellite of the skyplot: azimuth/elevation in degrees, C/N0 in dB-Hz. */
export interface SkySat {
  system: string;
  sv: number;
  azimuth_deg: number;
  elevation_deg: number;
  cn0_dbhz: number;
  locked: boolean;
  /** Pseudorange residual as the device reports it (raw: the unit is not documented). */
  pr_res?: number;
}
/** One constellation: in view, used, and the numbers of the satellites used. */
export interface SatSystem {
  type: string;
  in_view: number;
  used: number;
  used_ids: number[];
}
export interface AntennaDetail {
  status?: string;
  temp_c?: number;
  supply_voltage_v?: number;
  supply_current_ma?: number;
  delays?: string[];
  gains_db?: number[];
  center_frequency?: string;
  output_frequency?: string;
  software_revision?: string;
}
/**
 * The decoded meinbergOS REST API state. Each part is a data group the
 * administrator can keep private; a private group (and the position and
 * identifiers unless shown) is absent from the response.
 */
export interface ApiSnapshot {
  module?: string;
  receiver?: {
    model?: string;
    operation_mode?: string;
    clock_state?: string;
    clock_state_details?: string[];
    estimated_quality?: string;
    estimated_quality_ns?: number;
    master_ref?: string;
    master_ref_type?: string;
    holdover_state?: string;
    oscillator?: { type?: string; warmed_up?: boolean; dac_fine?: number; dac_calibration?: number };
    satellites?: { total_in_view?: number; total_used?: number; systems?: SatSystem[] };
  };
  antenna?: { status: string; connected?: boolean; short_circuit?: boolean; details?: AntennaDetail[] };
  position?: { latitude_deg?: number; longitude_deg?: number; altitude_m?: number; text?: string };
  system?: {
    model?: string;
    cpu_pct?: number;
    ram_pct?: number;
    ram_size_mb?: number;
    load?: number[];
    uptime_s?: number;
    power_supplies?: { index: number; state: string }[];
    psu_failed?: number;
  };
  skyplot?: { satellites: SkySat[] };
  identifiers?: {
    receiver_firmware?: string;
    receiver_fpga?: string;
    receiver_serial?: string;
    system_serial?: string;
    antenna_serials?: string[];
  };
}
export interface DeviceApi {
  t_ns: string;
  age_s: number;
  poll_interval_s: number;
  /** Older than three poll intervals: the card leaves it out. */
  stale: boolean;
  snapshot: ApiSnapshot;
  /** The open signal environment event, while that group is public. */
  signal_alert?: { text: string; title: string; worst_db: number; start_ns: string };
}

// ---- Signal environment (gnss-env) ----

export type GnssWindow = '1d' | '7d' | '14d';
export type GnssGroup = 'L1' | 'G1' | 'B1';

export interface GnssEvent {
  id: number;
  start_ns: string;
  end_ns: string | null;
  last_ns: string;
  open: boolean;
  title: string;
  summary: string;
  scope: string;
  kind: 'wideband' | 'narrowband' | 'single_band';
  worst_db: number;
  groups: string[];
  locks_dropped: boolean;
  used_dropped: boolean;
  n_obs: number;
}

export interface GnssHint {
  key: 'cn0_spread' | 'elevation_cn0' | 'position_jump' | 'delta_step' | string;
  title: string;
  status: 'no_indication' | 'indication' | 'unavailable';
  detail: string;
  values?: Record<string, number>;
}

/** One sky cell (5° elevation × 10° azimuth bins) over the window. */
export interface GnssCell {
  el_bin: number;
  az_bin: number;
  deficit_db: number | null;
  n: number;
  lock_ratio: number;
  pr_res_rms: number | null;
  class?: 'obstruction' | 'multipath';
  thin?: boolean;
  systems: string[];
}

export interface GnssCoverage {
  observations: number;
  poll_share: number;
  history_share: number;
  gaps: number;
  largest_gap_s: number;
  gap_s: number;
  first_ns: number;
  last_ns: number;
}

export interface GnssEnv {
  window: GnssWindow;
  learning: { ready: boolean; need_days: number; have_days: number; baseline_days: number; baseline_ns?: string };
  current: {
    t_ns: string;
    locked: number;
    groups: { group: GnssGroup; name: string; index_db: number | null; sats: number }[];
  } | null;
  active_event: GnssEvent | null;
  events: GnssEvent[];
  hints: GnssHint[];
  sky: {
    computed_ns: string;
    cells: GnssCell[];
    worst_cells: GnssCell[];
    worst_sats: { system: string; sv: number; median_db: number; n: number }[];
    coverage: GnssCoverage;
    repeatability: { value: number; sats: number } | null;
  } | null;
  timeline: { bucket_s: number; series: ApiSeries[] };
  thresholds: Record<string, number>;
}

/** The signal environment of a server, or null when the server has none (or it is private). */
export const fetchGnssEnv = (id: number, window: GnssWindow) =>
  getOptional<GnssEnv>(`/api/v1/servers/${id}/gnss-env?window=${window}`);
/** One series of a device API metric (idx: the constellation, or "" for a single series). */
export interface ApiSeries {
  idx: string;
  points: { t_ns: string; v: number }[];
}
export interface Alarm {
  id: number;
  name: string;
  description: string;
}

export interface ReqRates {
  average_over_s: number | null;
  rates: { t_ns: string; rate: number; window_s: number }[];
}

export interface MetricPoint {
  t_ns: string;
  int: number | null;
  uint: string | null;
  text: string | null;
}

export class HttpError extends Error {
  constructor(
    readonly status: number,
    url: string,
  ) {
    super(`${url}: HTTP ${status}`);
  }
}

/** Request settings; timeoutMs is changeable for tests. */
export const net = { timeoutMs: 15_000 };

/**
 * A signal that aborts after ms: AbortSignal.timeout where available, else an
 * AbortController with a timer (older browsers).
 */
export function timeoutSignal(ms: number): AbortSignal {
  if (typeof AbortSignal.timeout === 'function') return AbortSignal.timeout(ms);
  const c = new AbortController();
  setTimeout(() => c.abort(new DOMException('The operation timed out.', 'TimeoutError')), ms);
  return c.signal;
}

/**
 * GET as JSON. A request that takes longer than net.timeoutMs is aborted and
 * fails like any other, so a hung connection cannot hold up the refresh.
 */
export async function getJSON<T>(url: string): Promise<T> {
  const res = await fetch(url, { headers: { Accept: 'application/json' }, signal: timeoutSignal(net.timeoutMs) });
  if (!res.ok) throw new HttpError(res.status, url);
  return (await res.json()) as T;
}

/** Like getJSON, but a 404 is null (e.g. no SNMP snapshot yet). */
export async function getOptional<T>(url: string): Promise<T | null> {
  try {
    return await getJSON<T>(url);
  } catch (e) {
    if (e instanceof HttpError && e.status === 404) return null;
    throw e;
  }
}

/** A signal that aborts when any of the given ones does. */
export function anySignal(signals: AbortSignal[]): AbortSignal {
  const c = new AbortController();
  for (const s of signals) {
    if (s.aborted) {
      c.abort(s.reason);
      break;
    }
    s.addEventListener('abort', () => c.abort(s.reason), { once: true });
  }
  return c.signal;
}

/** The outcome of a request the server may refuse with 503 + Retry-After while busy. */
export type BusyOutcome<T> = { busy: false; data: T } | { busy: true; retryAfterS: number };

/** GET as JSON; a 503 is reported as busy with its Retry-After (s, default 5). */
export async function getJSONOrBusy<T>(
  url: string,
  opts: { signal?: AbortSignal; timeoutMs?: number } = {},
): Promise<BusyOutcome<T>> {
  const t = timeoutSignal(opts.timeoutMs ?? net.timeoutMs);
  const res = await fetch(url, {
    headers: { Accept: 'application/json' },
    signal: opts.signal ? anySignal([opts.signal, t]) : t,
  });
  if (res.status === 503) {
    const ra = Number(res.headers.get('Retry-After'));
    return { busy: true, retryAfterS: Number.isFinite(ra) && ra > 0 ? ra : 5 };
  }
  if (!res.ok) throw new HttpError(res.status, url);
  return { busy: false, data: (await res.json()) as T };
}

/** The numeric points of a metric series; text points record changes as text and are not values. */
export function numericPoints(points: MetricPoint[]): { t_ns: string; ns: number }[] {
  return points
    .filter((p): p is MetricPoint & { int: number } => typeof p.int === 'number')
    .map((p) => ({ t_ns: p.t_ns, ns: p.int }));
}

export const fetchServers = () => getJSON<ServerInfo[]>('/api/v1/servers');

/** The refclock offset metric of the LTNG profile; written as exact int ns every poll. */
export const REFCLOCK_OFFSET_KEY = 'mbgLtNgNtpRefclockOffset';
/** The refclock offset metric of the MEINBERG-OS profile (MIB UNITS ns), indexed by its refclock table row. */
export const MBGOS_REFCLOCK_OFFSET_KEY = 'mbgOsNtpRefclkOffset';

export interface MetricRef {
  key: string;
  idx: string;
}

/** The metric holding the device's refclock offset (exact int ns every poll), or null when the profile has none. */
export function refclockMetric(snmp: Pick<Snmp, 'profile' | 'snapshot'> | null): MetricRef | null {
  if (!snmp) return null;
  if (snmp.profile === 'ltng') return { key: REFCLOCK_OFFSET_KEY, idx: '0' };
  const i = snmp.snapshot?.ntp?.refclock_index;
  if (snmp.profile === 'mbgos' && typeof i === 'number') return { key: MBGOS_REFCLOCK_OFFSET_KEY, idx: String(i) };
  return null;
}

/** The parts of a card, each loaded by its own request. */
export type Part = 'samples' | 'status' | 'comparison' | 'snmp' | 'reqrate' | 'refclock' | 'device_api';

/**
 * Everything one card shows. A part is null when it has never been loaded
 * (or, for snmp, when the server has no snapshot: a 404). When a part's
 * request fails, its previous value is kept and the part is listed in
 * `failed`, so the card can say so instead of showing it as empty.
 */
export interface CardData {
  samples: Sample[] | null;
  status: Status | null;
  comparison: Comparison | null;
  snmp: Snmp | null;
  reqrate: ReqRates | null;
  /** Numeric refclock offset points only (text points record changes as text and are ignored). */
  refclockOffset: { t_ns: string; ns: number }[] | null;
  /** The device API snapshot (null: none, or no source). */
  deviceApi?: DeviceApi | null;
  /** Device API series of the last hour: antenna temperature, satellites used and mean C/N0 per constellation. */
  apiTemp?: ApiSeries[] | null;
  apiSats?: ApiSeries[] | null;
  apiCn0?: ApiSeries[] | null;
  /** Parts whose latest request failed. */
  failed: Part[];
}

type Outcome<T> = { ok: true; value: T } | { ok: false };

function attempt<T>(p: Promise<T>, what: string): Promise<Outcome<T>> {
  return p.then(
    (value) => ({ ok: true as const, value }),
    (err) => {
      console.error(`card: ${what} unavailable`, err);
      return { ok: false as const };
    },
  );
}

/**
 * Loads one card's data for the last hour (the API's default range). prev is
 * the card's current data: a part whose request fails keeps its value.
 */
export async function loadCard(s: ServerInfo, prev: CardData | null = null): Promise<CardData> {
  const base = `/api/v1/servers/${s.id}`;
  const failed: Part[] = [];
  const keep = <K extends Part>(part: K, key: keyof CardData, o: Outcome<unknown>) => {
    if (o.ok) return o.value;
    failed.push(part);
    return prev ? (prev[key] ?? null) : null;
  };
  const [samples, status, comparison, snmp, deviceApi] = await Promise.all([
    attempt(getJSON<Sample[]>(`${base}/samples`), 'samples'),
    attempt(getJSON<Status>(`${base}/status`), 'status'),
    attempt(getJSON<Comparison>(`${base}/comparison`), 'comparison'),
    s.snmp
      ? attempt(getOptional<Snmp>(`${base}/snmp`), 'snmp')
      : Promise.resolve({ ok: true as const, value: null }),
    s.device_api
      ? attempt(getOptional<DeviceApi>(`${base}/device-api`), 'device api')
      : Promise.resolve({ ok: true as const, value: null }),
  ]);
  const out: CardData = {
    samples: keep('samples', 'samples', samples) as Sample[] | null,
    status: keep('status', 'status', status) as Status | null,
    comparison: keep('comparison', 'comparison', comparison) as Comparison | null,
    snmp: keep('snmp', 'snmp', snmp) as Snmp | null,
    reqrate: null,
    refclockOffset: null,
    deviceApi: keep('device_api', 'deviceApi', deviceApi) as DeviceApi | null,
    apiTemp: null,
    apiSats: null,
    apiCn0: null,
    failed,
  };
  const api = out.deviceApi;
  if (api && !api.stale) {
    const series = (key: string, want: boolean) =>
      want
        ? attempt(getJSON<{ series: ApiSeries[] }>(`${base}/device-api/metrics?key=${key}`), `device api ${key}`).then((o) =>
            o.ok ? o.value.series : (prev?.[key === 'antenna_temp_c' ? 'apiTemp' : key === 'sats_used' ? 'apiSats' : 'apiCn0'] ?? null),
          )
        : Promise.resolve(null);
    const snap = api.snapshot;
    [out.apiTemp, out.apiSats, out.apiCn0] = await Promise.all([
      series('antenna_temp_c', !!snap.antenna),
      series('sats_used', !!snap.receiver?.satellites),
      series('cn0_mean', !!snap.skyplot),
    ]);
  }
  if (out.snmp) {
    const ref = refclockMetric(out.snmp);
    const metrics = ref
      ? attempt(
          getJSON<{ points: MetricPoint[] }>(
            `${base}/snmp/metrics?key=${encodeURIComponent(ref.key)}&idx=${encodeURIComponent(ref.idx)}`,
          ),
          'refclock offset',
        )
      : Promise.resolve({ ok: true as const, value: null });
    const [rr, m] = await Promise.all([attempt(getJSON<ReqRates>(`${base}/reqrate`), 'request rate'), metrics]);
    out.reqrate = keep('reqrate', 'reqrate', rr) as ReqRates | null;
    if (m.ok) {
      out.refclockOffset = m.value ? numericPoints(m.value.points) : null;
    } else {
      out.refclockOffset = keep('refclock', 'refclockOffset', m) as CardData['refclockOffset'];
    }
  }
  return out;
}
