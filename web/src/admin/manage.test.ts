import { describe, expect, it } from 'vitest';
import { ApiError } from './client';
import {
  auditQueryString,
  dashboardErrorKey,
  diffRows,
  facesValue,
  fieldErrors,
  impoliteInterval,
  INTERVALS,
  limitsBody,
  localToRfc3339,
  moved,
  pairAudit,
  serverBody,
  serverForm,
  snmpForm,
  unplaced,
  type AuditEntry,
  snmpBody,
  type LimitsForm,
  type ServerForm,
  type SnmpForm,
} from './manage';

const noLimits: LimitsForm = {
  offset: { value: '', unit: 'ms' },
  rootDist: { value: '', unit: 'ms' },
  delay: { value: '', unit: 'ms' },
  temp: '',
};

describe('fieldErrors', () => {
  it('takes the per-field messages of a validation error, with an optional prefix removed', () => {
    const e = new ApiError('validation', 400, 'x', { fields: { 'snmp.community': 'must not be empty', host: 'bad' } });
    expect(fieldErrors(e)).toEqual({ 'snmp.community': 'must not be empty', host: 'bad' });
    expect(fieldErrors(e, 'snmp.')).toEqual({ community: 'must not be empty', host: 'bad' });
    expect(fieldErrors(new ApiError('conflict', 409, 'x'))).toEqual({});
    expect(fieldErrors(new Error('x'))).toEqual({});
  });
});

describe('limitsBody', () => {
  it('sends exact nanoseconds, and null for an empty limit (which removes it)', () => {
    const r = limitsBody({
      offset: { value: '1.5', unit: 'ms' },
      rootDist: { value: '', unit: 'ms' },
      delay: { value: '250', unit: 'µs' },
      temp: '60',
    });
    expect(r).toEqual({ ok: true, limits: { offset_ns: 1_500_000, root_dist_ns: null, delay_ns: 250_000, temp_c: 60 } });
  });

  it('names the field that cannot be read', () => {
    const r = limitsBody({ ...noLimits, delay: { value: '0.5', unit: 'ns' } });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(Object.keys(r.errors)).toEqual(['limits.delay_ns']);
    const t = limitsBody({ ...noLimits, temp: 'hot' });
    if (!t.ok) expect(Object.keys(t.errors)).toEqual(['limits.temp_c']);
  });
});

describe('serverBody', () => {
  const form: ServerForm = {
    host: ' ntp.example.org ',
    port: '123',
    label: 'Lab',
    description: '',
    enabled: true,
    public: false,
    reference: false,
    interval: '64',
    limits: noLimits,
  };

  it('builds the request, numbers as numbers', () => {
    const r = serverBody(form);
    expect(r).toEqual({
      ok: true,
      body: {
        host: 'ntp.example.org',
        port: 123,
        label: 'Lab',
        description: '',
        enabled: true,
        public: false,
        reference: false,
        interval_s: 64,
        limits: { offset_ns: null, root_dist_ns: null, delay_ns: null, temp_c: null },
      },
    });
  });

  it('stops at a port that is not a number (the server would only say "bad request")', () => {
    const r = serverBody({ ...form, port: 'ntp' });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.port).toBeTruthy();
  });
});

describe('snmpBody', () => {
  const form: SnmpForm = {
    enabled: true,
    version: '2c',
    port: '161',
    profile: 'auto',
    interval: '60',
    showPosition: false,
    showIdentifiers: true,
    community: '',
    v3User: '',
    v3AuthProto: 'SHA256',
    v3AuthPass: '',
    v3PrivProto: 'AES',
    v3PrivPass: '',
  };

  it('leaves out a credential that was not typed, so the stored one is kept', () => {
    const r = snmpBody(form);
    expect(r.ok).toBe(true);
    if (r.ok) {
      expect(r.body).toEqual({
        enabled: true,
        version: '2c',
        port: 161,
        profile: 'auto',
        interval_s: 60,
        show_position: false,
        show_identifiers: true,
      });
      expect('community' in r.body).toBe(false);
    }
  });

  it('sends what was typed, for the chosen version only', () => {
    const v2 = snmpBody({ ...form, community: 'public-ro', v3AuthPass: 'ignored-here' });
    if (v2.ok) expect(v2.body).toMatchObject({ community: 'public-ro' });
    if (v2.ok) expect('v3_auth_pass' in v2.body).toBe(false);
    const v3 = snmpBody({ ...form, version: '3', community: 'ignored', v3User: 'monitor', v3AuthPass: 'auth-pass-1', v3PrivPass: '' });
    expect(v3.ok).toBe(true);
    if (v3.ok) {
      expect(v3.body).toMatchObject({ version: '3', v3_user: 'monitor', v3_auth_proto: 'SHA256', v3_auth_pass: 'auth-pass-1', v3_priv_proto: 'AES' });
      expect('community' in v3.body).toBe(false);
      expect('v3_priv_pass' in v3.body).toBe(false);
    }
  });

  it('stops at numbers that are not numbers', () => {
    const r = snmpBody({ ...form, interval: 'often' });
    expect(r.ok).toBe(false);
    if (!r.ok) expect(r.errors.interval_s).toBeTruthy();
  });
});

describe('dashboard helpers', () => {
  const keys = ['site_title', 'faces_enabled', 'default_face', 'beep_short_hz', 'beep_short_ms'];
  it('finds the setting a server message is about', () => {
    expect(dashboardErrorKey('beep_short_hz: want an integer from 100 to 10000', keys)).toBe('beep_short_hz');
    expect(dashboardErrorKey('site_title must be 1 to 80 characters', keys)).toBe('site_title');
    expect(dashboardErrorKey('default_face digital is not among the enabled faces', keys)).toBe('default_face');
    expect(dashboardErrorKey('something else', keys)).toBeNull();
  });
  it('joins the enabled faces in the given order', () => {
    expect(facesValue(['digital', 'analog', 'led'], { digital: true, analog: false, led: true })).toBe('digital,led');
  });
});

describe('moved', () => {
  it('moves one id up or down and leaves the ends alone', () => {
    expect(moved([1, 2, 3], 1, -1)).toEqual([2, 1, 3]);
    expect(moved([1, 2, 3], 1, 1)).toEqual([1, 3, 2]);
    expect(moved([1, 2, 3], 0, -1)).toBeNull();
    expect(moved([1, 2, 3], 2, 1)).toBeNull();
  });
});

describe('diffRows', () => {
  it('lists what changed, a secret as the marker on both sides', () => {
    expect(
      diffRows({
        label: { from: 'A', to: 'B' },
        community: '<changed>',
        public: { from: false, to: true },
      }),
    ).toEqual([
      { key: 'community', before: '<changed>', after: '<changed>' },
      { key: 'label', before: 'A', after: 'B' },
      { key: 'public', before: 'false', after: 'true' },
    ]);
  });
  it('names nested fields with dots, shows added and removed values, and lists as JSON', () => {
    expect(
      diffRows({
        limits: { offset_ns: { from: null, to: 1500000 }, temp_c: { from: 60, to: null } },
        snmp: { v3_auth_pass: '<changed>', version: { from: '2c', to: '3' } },
        ids: { from: [1, 2], to: [2, 1] },
      }),
    ).toEqual([
      { key: 'ids', before: '[1,2]', after: '[2,1]' },
      { key: 'limits.offset_ns', before: '', after: '1500000' },
      { key: 'limits.temp_c', before: '60', after: '' },
      { key: 'snmp.v3_auth_pass', before: '<changed>', after: '<changed>' },
      { key: 'snmp.version', before: '2c', after: '3' },
    ]);
  });
  it('lists an object that was added or removed as a whole field by field', () => {
    expect(diffRows({ snmp: { from: null, to: { version: '2c', community: '<changed>', limits: { a: 1 } } } })).toEqual([
      { key: 'snmp.community', before: '', after: '<changed>' },
      { key: 'snmp.limits.a', before: '', after: '1' },
      { key: 'snmp.version', before: '', after: '2c' },
    ]);
    expect(diffRows({ snmp: { from: { version: '3' }, to: null } })).toEqual([{ key: 'snmp.version', before: '3', after: '' }]);
  });
  it('is empty for no diff or an unexpected shape', () => {
    expect(diffRows(null)).toEqual([]);
    expect(diffRows('x')).toEqual([]);
    expect(diffRows({})).toEqual([]);
    expect(diffRows([1])).toEqual([]);
  });
});

describe('audit query', () => {
  it('builds the query from the filters that are set', () => {
    expect(auditQueryString({ actor: '', action: '', result: '', from: '', to: '' }, null, 50)).toBe('limit=50');
    expect(
      auditQueryString({ actor: 'e2e-admin', action: 'server.*', result: 'failure', from: '2026-11-24T10:00:00.000Z', to: '' }, 'c 1', 25),
    ).toBe('actor=e2e-admin&action=server.*&result=failure&from=2026-11-24T10%3A00%3A00.000Z&limit=25&cursor=c+1');
  });
  it('turns a local date-time field into RFC 3339 UTC', () => {
    expect(localToRfc3339('')).toBe('');
    expect(localToRfc3339('nonsense')).toBeNull();
    const out = localToRfc3339('2026-11-24T12:30');
    expect(out).toBe(new Date(2026, 10, 24, 12, 30).toISOString());
  });
});

describe('forms from stored records', () => {
  it('a stored server round-trips through its form', () => {
    const stored = {
      id: 3,
      version: '0123456789abcdef',
      host: 'ntp.example.org',
      port: 123,
      label: 'Lab',
      description: 'd',
      enabled: true,
      public: true,
      reference: false,
      interval_s: 128,
      effective_interval_s: 128,
      backoff_mult: 1,
      state: 'active',
      limits: { offset_ns: 1_500_000, root_dist_ns: null, delay_ns: 7, temp_c: -5 },
      snmp: null,
    };
    const f = serverForm(stored);
    expect(f.limits.offset).toEqual({ value: '1.5', unit: 'ms' });
    expect(f.limits.rootDist.value).toBe('');
    const r = serverBody(f);
    expect(r.ok && r.body).toMatchObject({ host: 'ntp.example.org', port: 123, interval_s: 128, limits: stored.limits });
  });

  it('offers 1 s to 1024 s in powers of two and warns below 16 s', () => {
    expect(INTERVALS).toEqual([1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024]);
    for (const i of [1, 2, 4, 8]) expect(impoliteInterval(String(i))).toBe(true);
    for (const i of [16, 32, 64, 1024]) expect(impoliteInterval(String(i))).toBe(false);
    expect(impoliteInterval('')).toBe(false);
    const r = serverBody({ ...serverForm(null), host: 'lantime.lan', label: 'L', interval: '1' });
    expect(r.ok && r.body).toMatchObject({ interval_s: 1 });
  });

  it('a new server starts from the defaults', () => {
    expect(serverForm(null)).toMatchObject({ port: '123', interval: '64', enabled: true, public: false });
  });

  it('the SNMP form never takes a credential from the server', () => {
    const f = snmpForm({
      enabled: true,
      version: '3',
      port: 161,
      profile: 'ltng',
      detected_profile: 'ltng',
      interval_s: 30,
      show_position: true,
      show_identifiers: false,
      community: 'not set',
      v3_user: 'monitor',
      v3_auth_proto: 'SHA512',
      v3_auth_pass: 'set',
      v3_priv_proto: 'AES256',
      v3_priv_pass: 'set',
      last_ok: '',
      last_error: '',
      last_error_at: '',
    });
    expect(f).toMatchObject({ version: '3', v3User: 'monitor', v3AuthProto: 'SHA512', community: '', v3AuthPass: '', v3PrivPass: '' });
    expect(snmpForm(null)).toMatchObject({ version: '2c', port: '161', interval: '60', profile: 'auto' });
  });
});

describe('unplaced', () => {
  it('gives the messages of fields the form has no place for', () => {
    expect(unplaced({ host: 'bad', version: 'is required', other: 'x' }, ['host', 'port'])).toBe('other: x; version: is required');
    expect(unplaced({ host: 'bad' }, ['host'])).toBeNull();
    expect(unplaced({}, [])).toBeNull();
  });
});

describe('pairAudit', () => {
  const e = (id: number, result: string, request_id: string, action = 'server.update'): AuditEntry => ({
    id,
    time: `2026-11-25T10:00:${String(id).padStart(2, '0')}Z`,
    actor_id: 1,
    actor_name: 'a',
    ip: '',
    ua: '',
    action,
    object: '',
    result,
    reason: '',
    diff: null,
    request_id,
  });

  it('folds a "requested" entry into the outcome of the same request', () => {
    const rows = pairAudit([e(4, 'success', 'r2'), e(3, 'requested', 'r2'), e(2, 'failure', 'r1'), e(1, 'requested', 'r1')]);
    expect(rows.map((r) => [r.entry.id, r.requested?.id ?? null])).toEqual([
      [4, 3],
      [2, 1],
    ]);
  });

  it('keeps a request without an outcome on the page as its own row', () => {
    const rows = pairAudit([e(5, 'requested', 'r3'), e(4, 'success', 'r2'), e(3, 'requested', 'r2')]);
    expect(rows.map((r) => [r.entry.id, r.entry.result, r.requested?.id ?? null])).toEqual([
      [5, 'requested', null],
      [4, 'success', 3],
    ]);
  });

  it('leaves entries without a request id alone (sign-in events, older rows)', () => {
    const rows = pairAudit([e(3, 'success', '', 'login'), e(2, 'requested', ''), e(1, 'failure', '', 'login')]);
    expect(rows.map((r) => r.entry.id)).toEqual([3, 2, 1]);
    expect(rows.every((r) => r.requested === null)).toBe(true);
  });
});
