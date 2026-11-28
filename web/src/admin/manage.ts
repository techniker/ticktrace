// Types of the admin API's management endpoints (internal/admin,
// internal/adminsvc) and the logic of the management forms, kept apart
// from the components so it can be tested.

import { ApiError } from './client';
import { fromNs, parseTemp, toNs, type DurationUnit } from './units';

// ---- API shapes ----

export interface Limits {
  offset_ns: number | null;
  root_dist_ns: number | null;
  delay_ns: number | null;
  temp_c: number | null;
}

/** The SNMP block as the server shows it: each credential reads "set" or "not set". */
export interface SnmpView {
  enabled: boolean;
  version: '2c' | '3';
  port: number;
  profile: string;
  detected_profile: string;
  interval_s: number;
  show_position: boolean;
  show_identifiers: boolean;
  community: string;
  v3_user: string;
  v3_auth_proto: string;
  v3_auth_pass: string;
  v3_priv_proto: string;
  v3_priv_pass: string;
  last_ok: string;
  last_error: string;
  last_error_at: string;
}

export interface Server {
  id: number;
  /** The record's version; an update must send back the one it was based on. */
  version: string;
  host: string;
  port: number;
  label: string;
  description: string;
  enabled: boolean;
  public: boolean;
  reference: boolean;
  interval_s: number;
  effective_interval_s: number;
  backoff_mult: number;
  state: string;
  limits: Limits;
  snmp: SnmpView | null;
  /** Set by an update that had a side effect (SNMP credentials cleared). */
  notice?: string;
}

export interface NtpRequest {
  t1: string;
  t2: string;
  t3: string;
  t4: string;
  offset_ns: number | null;
  delay_ns: number | null;
  uncertainty_ns: number | null;
  li: number | null;
  stratum: number | null;
  poll: number | null;
  precision: number | null;
  root_delay_ns: number | null;
  root_disp_ns: number | null;
  refid: string;
  kiss: string;
  unsync: boolean;
  reject: string;
  tx_src: string;
  rx_src: string;
}

export interface SnmpValue {
  key: string;
  idx: string;
  value: string;
}

export interface TestResult {
  server_id: number;
  warning: string;
  ntp: { addr: string; best: number; kiss: string; error: string; requests: NtpRequest[] | null } | null;
  snmp_status: string;
  snmp: {
    ok: boolean;
    profile: string;
    duration_ns: number;
    at: string;
    error: string;
    metrics: SnmpValue[] | null;
    states: SnmpValue[] | null;
    snapshot: unknown;
    rate: { per_second: number; window_ns: number } | null;
  } | null;
}

export interface DashboardSettings {
  keys: string[];
  values: Record<string, string>;
  defaults: Record<string, string>;
}

export interface Link {
  id: number;
  position: number;
  title: string;
  url: string;
}

export interface TextBlock {
  id: number;
  position: number;
  markdown: string;
}

export interface RetentionSeries {
  series: string;
  effective_s: number;
  forever: boolean;
  default_s: number;
  minimum_s: number;
  custom: boolean;
  invalid: string;
  stored: string;
}

export interface RetentionResult {
  series: string;
  from_s: number;
  to_s: number;
  shortening: boolean;
  rows_up_to: number | null;
  applied: boolean;
}

export interface User {
  id: number;
  username: string;
  disabled: boolean;
  must_change_password: boolean;
  /** Locked after too many failed sign-ins (separate from disabled). */
  locked: boolean;
  totp_enabled: boolean;
  created_at: string;
  /** Set when an action left something to do (enabled, but still locked). */
  notice?: string;
}

export interface AuditEntry {
  id: number;
  time: string;
  actor_id: number;
  actor_name: string;
  ip: string;
  ua: string;
  action: string;
  object: string;
  result: string;
  reason: string;
  diff: unknown;
  /** The id of the request behind the entry; its "requested" and outcome entries share it. */
  request_id: string;
}

export interface Health {
  host_clock: {
    available: boolean;
    at: string;
    synced: boolean;
    status: number;
    maxerror_us: number;
    esterror_us: number;
    offset_ns: number;
    freq_ppb: number;
    tai: number;
  };
  timestamping: { tx: string; rx: string };
  network_mode: string;
  interface: string;
  hardware_timestamping: { interface: string; status: string; detail: string; note: string };
  snmp_errors: { server_id: number; label: string; time: string; error: string }[] | null;
  kod_events: { server_id: number; label: string; time: string; epoch: number; kiss: string }[] | null;
  backed_off: { id: number; label: string; backoff_mult: number; state: string; effective_interval_s: number }[] | null;
}

// ---- Fixed choices (internal/adminval) ----

export const INTERVALS = [1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024] as const;
/** Intervals below this (seconds) are for servers one operates (adminval.MinPoliteIntervalS). */
export const MIN_POLITE_INTERVAL_S = 16;

/** Whether the chosen interval needs the etiquette warning (only for servers you operate). */
export function impoliteInterval(interval: string): boolean {
  const n = Number(interval);
  return Number.isFinite(n) && n > 0 && n < MIN_POLITE_INTERVAL_S;
}
export const SNMP_PROFILES = ['auto', 'ltng', 'mbgos', 'lt'] as const;
export const V3_AUTH_PROTOS = ['SHA224', 'SHA256', 'SHA384', 'SHA512'] as const;
export const V3_PRIV_PROTOS = ['AES', 'AES192', 'AES256'] as const;
export const FACES = ['digital', 'analog', 'led'] as const;

/** The audit actions the server writes, for the filter's suggestions. */
export const AUDIT_ACTIONS = [
  'login',
  'login.totp',
  'login.recovery',
  'logout',
  'logout_others',
  'lockout',
  'password.change',
  'totp.enrol_start',
  'totp.enable',
  'totp.disable',
  'recovery_codes.regenerate',
  'csrf_reject',
  'rate_limited',
  'bootstrap',
  'server.*',
  'server.create',
  'server.update',
  'server.delete',
  'server.snmp.set',
  'server.snmp.remove',
  'server.api.set',
  'server.api.remove',
  'server.api.test',
  'server.test',
  'server.rate_reset',
  'comparison.set',
  'signal_env.set',
  'dashboard.set',
  'link.*',
  'text.*',
  'retention.set',
  'graph.*',
  'graph.create',
  'graph.update',
  'graph.rename',
  'graph.delete',
  'user.*',
  'user.create',
  'user.disable',
  'user.enable',
  'user.delete',
  'user.set_password',
  'user.unlock',
  'cli.*',
] as const;

// ---- Errors ----

/**
 * The server's messages per field of a validation error; {} for any other
 * error. A prefix ("snmp.") is removed from the field names.
 */
export function fieldErrors(e: unknown, prefix = ''): Record<string, string> {
  if (!(e instanceof ApiError) || e.kind !== 'validation' || !e.fields) return {};
  const out: Record<string, string> = {};
  for (const [k, v] of Object.entries(e.fields)) out[prefix !== '' && k.startsWith(prefix) ? k.slice(prefix.length) : k] = v;
  return out;
}

/**
 * The messages of fields a form has no place for (e.g. "version"), as one
 * line for the form's general error; null when every message has its field.
 */
export function unplaced(errors: Record<string, string>, known: readonly string[]): string | null {
  const rest = Object.keys(errors)
    .filter((k) => !known.includes(k))
    .sort()
    .map((k) => `${k}: ${errors[k]}`);
  return rest.length > 0 ? rest.join('; ') : null;
}

// ---- Server form ----

export interface DurationField {
  value: string;
  unit: DurationUnit;
}

export interface LimitsForm {
  offset: DurationField;
  rootDist: DurationField;
  delay: DurationField;
  temp: string;
}

export interface ServerForm {
  host: string;
  port: string;
  label: string;
  description: string;
  enabled: boolean;
  public: boolean;
  reference: boolean;
  interval: string;
  limits: LimitsForm;
}

const emptyDuration = (): DurationField => ({ value: '', unit: 'ms' });
const durationField = (ns: number | null): DurationField => (ns === null ? emptyDuration() : fromNs(ns));

/** The form of a stored server, or of a new one with the server's defaults. */
export function serverForm(s: Server | null): ServerForm {
  if (!s) {
    return {
      host: '',
      port: '123',
      label: '',
      description: '',
      enabled: true,
      public: false,
      reference: false,
      interval: '64',
      limits: { offset: emptyDuration(), rootDist: emptyDuration(), delay: emptyDuration(), temp: '' },
    };
  }
  return {
    host: s.host,
    port: String(s.port),
    label: s.label,
    description: s.description,
    enabled: s.enabled,
    public: s.public,
    reference: s.reference,
    interval: String(s.interval_s),
    limits: {
      offset: durationField(s.limits.offset_ns),
      rootDist: durationField(s.limits.root_dist_ns),
      delay: durationField(s.limits.delay_ns),
      temp: s.limits.temp_c === null ? '' : String(s.limits.temp_c),
    },
  };
}

/** The SNMP form of a stored block (credentials always empty), or the defaults. */
export function snmpForm(v: SnmpView | null): SnmpForm {
  return {
    enabled: v ? v.enabled : true,
    version: v ? v.version : '2c',
    port: String(v ? v.port : 161),
    profile: v ? v.profile || 'auto' : 'auto',
    interval: String(v ? v.interval_s : 60),
    showPosition: v ? v.show_position : false,
    showIdentifiers: v ? v.show_identifiers : false,
    community: '',
    v3User: v ? v.v3_user : '',
    v3AuthProto: v && v.v3_auth_proto ? v.v3_auth_proto : 'SHA256',
    v3AuthPass: '',
    v3PrivProto: v && v.v3_priv_proto ? v.v3_priv_proto : 'AES',
    v3PrivPass: '',
  };
}

type Built<T> = { ok: true; body: T } | { ok: false; errors: Record<string, string> };

const NOT_EXACT = 'Enter a number that is a whole number of nanoseconds, or leave it empty for no limit.';

/** The limits as the API takes them; an empty field is null, which removes the limit. */
export function limitsBody(f: LimitsForm): { ok: true; limits: Limits } | { ok: false; errors: Record<string, string> } {
  const errors: Record<string, string> = {};
  const dur = (field: string, d: DurationField): number | null => {
    if (d.value.trim() === '') return null;
    const ns = toNs(d.value, d.unit);
    if (ns === null) errors[field] = NOT_EXACT;
    return ns;
  };
  const limits: Limits = {
    offset_ns: dur('limits.offset_ns', f.offset),
    root_dist_ns: dur('limits.root_dist_ns', f.rootDist),
    delay_ns: dur('limits.delay_ns', f.delay),
    temp_c: null,
  };
  const t = parseTemp(f.temp);
  if (t.ok) limits.temp_c = t.value;
  else errors['limits.temp_c'] = 'Enter whole degrees Celsius, or leave it empty for no limit.';
  return Object.keys(errors).length > 0 ? { ok: false, errors } : { ok: true, limits };
}

/** A whole number typed into a field, or null. */
function whole(text: string): number | null {
  const t = text.trim();
  return /^\d{1,9}$/.test(t) ? Number(t) : null;
}

/** The body of a server create or update. Only what the server could not name is checked here. */
export function serverBody(f: ServerForm): Built<Record<string, unknown>> {
  const errors: Record<string, string> = {};
  const port = whole(f.port);
  if (port === null) errors.port = 'Enter a port number.';
  const interval = whole(f.interval);
  if (interval === null) errors.interval_s = 'Choose an interval.';
  const l = limitsBody(f.limits);
  if (!l.ok) Object.assign(errors, l.errors);
  if (Object.keys(errors).length > 0 || !l.ok) return { ok: false, errors };
  return {
    ok: true,
    body: {
      host: f.host.trim(),
      port,
      label: f.label.trim(),
      description: f.description,
      enabled: f.enabled,
      public: f.public,
      reference: f.reference,
      interval_s: interval,
      limits: l.limits,
    },
  };
}

// ---- SNMP form ----

export interface SnmpForm {
  enabled: boolean;
  version: '2c' | '3';
  port: string;
  profile: string;
  interval: string;
  showPosition: boolean;
  showIdentifiers: boolean;
  /** Write-only: never filled from the server; empty keeps the stored value. */
  community: string;
  v3User: string;
  v3AuthProto: string;
  v3AuthPass: string;
  v3PrivProto: string;
  v3PrivPass: string;
}

/**
 * The body of an SNMP update. A credential that was not typed is left out,
 * which keeps the stored one; only the chosen version's fields are sent.
 */
export function snmpBody(f: SnmpForm): Built<Record<string, unknown>> {
  const errors: Record<string, string> = {};
  const port = whole(f.port);
  if (port === null) errors.port = 'Enter a port number.';
  const interval = whole(f.interval);
  if (interval === null) errors.interval_s = 'Enter the interval in seconds.';
  if (Object.keys(errors).length > 0) return { ok: false, errors };
  const body: Record<string, unknown> = {
    enabled: f.enabled,
    version: f.version,
    port,
    profile: f.profile,
    interval_s: interval,
    show_position: f.showPosition,
    show_identifiers: f.showIdentifiers,
  };
  if (f.version === '2c') {
    if (f.community !== '') body.community = f.community;
  } else {
    body.v3_user = f.v3User;
    body.v3_auth_proto = f.v3AuthProto;
    body.v3_priv_proto = f.v3PrivProto;
    if (f.v3AuthPass !== '') body.v3_auth_pass = f.v3AuthPass;
    if (f.v3PrivPass !== '') body.v3_priv_pass = f.v3PrivPass;
  }
  return { ok: true, body };
}

// ---- Device API (meinbergOS REST) ----

/** The device API block of a server as the admin API shows it (the password only as set / not set). */
export interface DeviceApiView {
  enabled: boolean;
  base_url: string;
  username: string;
  password: string;
  tls_pin_sha256: string;
  interval_s: number;
  public_receiver: boolean;
  public_antenna: boolean;
  public_system: boolean;
  public_skyplot: boolean;
  /** The signal environment analysis (interference, multipath and spoofing indicators). */
  public_signal_env: boolean;
  /** Follow the server's SNMP flags (hidden without SNMP). */
  public_position: boolean;
  public_identifiers: boolean;
  /** ok, never, or the kind of the last error: unauthorized, unreachable, tls, error. */
  status: string;
  last_ok: string;
  last_error: string;
  last_error_kind: string;
  last_error_at: string;
}

export interface DeviceApiTest {
  ok: boolean;
  at: string;
  duration_ns: number;
  error: string;
  error_kind: string;
  partial: string[];
  tls: {
    fingerprint_sha256: string;
    chain_verified: boolean;
    chain_error?: string;
    pinned: boolean;
    pin_matches: boolean;
    subject?: string;
    not_after?: string;
  };
  snapshot: Record<string, unknown> | null;
  /** Whether the unit's sky history can be read (absent: this process cannot tell). */
  history?: { available: boolean; files: number; note: string } | null;
}

export interface ApiForm {
  enabled: boolean;
  baseUrl: string;
  username: string;
  /** Write-only: never filled from the server; empty keeps the stored value. */
  password: string;
  interval: string;
  publicReceiver: boolean;
  publicAntenna: boolean;
  publicSystem: boolean;
  publicSkyplot: boolean;
  publicSignalEnv: boolean;
}

/** The device API form of a stored block (password always empty), or the defaults (every group public). */
export function apiForm(v: DeviceApiView | null): ApiForm {
  return {
    enabled: v ? v.enabled : true,
    baseUrl: v ? v.base_url : '',
    username: v ? v.username : '',
    password: '',
    interval: String(v ? v.interval_s : 60),
    publicReceiver: v ? v.public_receiver : true,
    publicAntenna: v ? v.public_antenna : true,
    publicSystem: v ? v.public_system : true,
    publicSkyplot: v ? v.public_skyplot : true,
    publicSignalEnv: v ? (v.public_signal_env ?? true) : true,
  };
}

/**
 * The body of a device API update. The password is left out when not
 * typed (the stored one is kept while the base URL stays the same); the
 * pin is not part of the form (it is set by trusting a tested certificate).
 */
export function apiBody(f: ApiForm): Built<Record<string, unknown>> {
  const errors: Record<string, string> = {};
  const interval = whole(f.interval);
  if (interval === null) errors.interval_s = 'Enter the interval in seconds.';
  else if (interval < 10 || interval > 600) errors.interval_s = 'Enter 10 to 600 seconds.';
  if (f.username.trim() === '') errors.username = 'Enter the user name of the API account.';
  if (Object.keys(errors).length > 0) return { ok: false, errors };
  const body: Record<string, unknown> = {
    enabled: f.enabled,
    base_url: f.baseUrl.trim(),
    username: f.username.trim(),
    interval_s: interval,
    public_receiver: f.publicReceiver,
    public_antenna: f.publicAntenna,
    public_system: f.publicSystem,
    public_skyplot: f.publicSkyplot,
    public_signal_env: f.publicSignalEnv,
  };
  if (f.password !== '') body.password = f.password;
  return { ok: true, body };
}

/** The status line of a device API block. */
export function apiStatusText(v: DeviceApiView): string {
  switch (v.status) {
    case 'ok':
      return 'API: last OK';
    case 'never':
      return 'API: not polled yet';
    case 'unauthorized':
      return 'API: unauthorized';
    case 'unreachable':
      return 'API: unreachable';
    case 'tls':
      return 'API: certificate not trusted';
    default:
      return 'API: error';
  }
}

/** A SHA-256 fingerprint in colon-separated upper-case pairs, as browsers show it. */
export function fingerprintText(hex: string): string {
  return (hex.toUpperCase().match(/.{1,2}/g) ?? []).join(':');
}

// ---- Dashboard settings ----

/**
 * The setting a dashboard validation message is about. The server reports
 * them all under one field with the key at the start of the message.
 */
export function dashboardErrorKey(message: string, keys: readonly string[]): string | null {
  // Longest first, so that beep_short_hz is not taken for a shorter key.
  for (const k of [...keys].sort((a, b) => b.length - a.length)) {
    if (message.startsWith(k) && !/[a-z0-9_]/.test(message.charAt(k.length))) return k;
  }
  return null;
}

/** The faces_enabled value from the ticked faces, in the given order. */
export function facesValue(faces: readonly string[], on: Record<string, boolean>): string {
  return faces.filter((f) => on[f]).join(',');
}

// ---- Ordering ----

/** ids with the one at index moved by delta (-1 up, +1 down); null at the ends. */
export function moved(ids: readonly number[], index: number, delta: -1 | 1): number[] | null {
  const to = index + delta;
  if (index < 0 || index >= ids.length || to < 0 || to >= ids.length) return null;
  const out = [...ids];
  [out[index], out[to]] = [out[to], out[index]];
  return out;
}

// ---- Audit log ----

export interface DiffRow {
  /** The field, with a dot for each level of nesting ("limits.offset_ns"). */
  key: string;
  before: string;
  after: string;
}

/** The marker the server writes in place of a changed secret. */
export const REDACTED = '<changed>';

function shown(v: unknown): string {
  if (v === undefined || v === null) return '';
  return typeof v === 'string' ? v : JSON.stringify(v);
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return v !== null && typeof v === 'object' && !Array.isArray(v);
}

/** The fields of an object as rows on one side (an object that was added or removed as a whole). */
function side(key: string, obj: Record<string, unknown>, which: 'before' | 'after'): DiffRow[] {
  return Object.keys(obj)
    .sort()
    .flatMap((k) => {
      const v = obj[k];
      if (isRecord(v)) return side(`${key}.${k}`, v, which);
      const text = shown(v);
      return [{ key: `${key}.${k}`, before: which === 'before' ? text : '', after: which === 'after' ? text : '' }];
    });
}

/** One changed field. A whole object that appeared or went is listed field by field. */
function pair(key: string, from: unknown, to: unknown): DiffRow[] {
  const gone = from === null || from === undefined;
  const none = to === null || to === undefined;
  if (gone && isRecord(to)) return side(key, to, 'after');
  if (none && isRecord(from)) return side(key, from, 'before');
  return [{ key, before: shown(from), after: shown(to) }];
}

/**
 * An audit diff as rows, sorted by field. The server stores only what
 * changed (internal/auth AuditDiff): a field is {"from": old, "to": new}, a
 * changed secret is just the marker "<changed>" (shown as it is, on both
 * sides), and a nested object is a diff of the same shape.
 */
export function diffRows(diff: unknown, prefix = ''): DiffRow[] {
  if (!isRecord(diff)) return [];
  const rows: DiffRow[] = [];
  for (const k of Object.keys(diff).sort()) {
    const v = diff[k];
    const key = prefix + k;
    if (isRecord(v)) {
      const names = Object.keys(v);
      if (names.length === 2 && 'from' in v && 'to' in v) rows.push(...pair(key, v.from, v.to));
      else rows.push(...diffRows(v, `${key}.`));
    } else if (v === REDACTED) {
      rows.push({ key, before: REDACTED, after: REDACTED });
    } else {
      rows.push({ key, before: '', after: shown(v) });
    }
  }
  return rows;
}

export interface AuditRow {
  /** The entry to show: the outcome of a request, or an entry that stands alone. */
  entry: AuditEntry;
  /** The "requested" entry of the same request, written before the change was tried. */
  requested: AuditEntry | null;
}

/**
 * The loaded audit entries as rows. Every change is logged twice under one
 * request id: "requested" before it is tried, then its outcome. The two are
 * shown as one row (the outcome, with the request's time in its details). A
 * request whose outcome is not among the loaded entries stays a row of its
 * own, labelled "requested".
 */
export function pairAudit(entries: readonly AuditEntry[]): AuditRow[] {
  const requested = new Map<string, AuditEntry>();
  const outcome = new Set<string>();
  for (const e of entries) {
    if (!e.request_id) continue;
    if (e.result === 'requested') requested.set(e.request_id, e);
    else outcome.add(e.request_id);
  }
  const rows: AuditRow[] = [];
  for (const e of entries) {
    if (e.request_id && e.result === 'requested' && outcome.has(e.request_id)) continue;
    const req = e.request_id && e.result !== 'requested' ? (requested.get(e.request_id) ?? null) : null;
    rows.push({ entry: e, requested: req });
  }
  return rows;
}

export interface AuditFilters {
  actor: string;
  action: string;
  result: string;
  /** RFC 3339, or empty. */
  from: string;
  to: string;
}

/** The query string of one audit page. */
export function auditQueryString(f: AuditFilters, cursor: string | null, limit: number): string {
  const q = new URLSearchParams();
  if (f.actor.trim() !== '') q.set('actor', f.actor.trim());
  if (f.action.trim() !== '') q.set('action', f.action.trim());
  if (f.result !== '') q.set('result', f.result);
  if (f.from !== '') q.set('from', f.from);
  if (f.to !== '') q.set('to', f.to);
  q.set('limit', String(limit));
  if (cursor) q.set('cursor', cursor);
  return q.toString();
}

/** A datetime-local value (local time) as RFC 3339 UTC; '' stays '', null when unreadable. */
export function localToRfc3339(local: string): string | null {
  if (local === '') return '';
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(local);
  if (!m) return null;
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]), Number(m[4]), Number(m[5]), Number(m[6] ?? '0'));
  return Number.isNaN(d.getTime()) ? null : d.toISOString();
}

/** An RFC 3339 time for reading: local date and time, to the second. */
export function showTime(rfc3339: string): string {
  if (!rfc3339) return '–';
  const d = new Date(rfc3339);
  if (Number.isNaN(d.getTime())) return rfc3339;
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}
