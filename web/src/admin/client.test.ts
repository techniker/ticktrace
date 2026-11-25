import { afterEach, describe, expect, it, vi } from 'vitest';
import { ApiError, createClient } from './client';

interface Call {
  url: string;
  method: string;
  headers: Record<string, string>;
  body: string | undefined;
  credentials: string | undefined;
}

type Reply = { status?: number; json?: unknown; headers?: Record<string, string> } | Error;

/** A fetch that answers from a queue per "METHOD path" and records every call. */
function fakeFetch(script: Record<string, Reply[]>) {
  const calls: Call[] = [];
  const f = async (url: string, init: RequestInit = {}) => {
    const method = init.method ?? 'GET';
    calls.push({
      url,
      method,
      headers: { ...(init.headers as Record<string, string>) },
      body: init.body as string | undefined,
      credentials: init.credentials,
    });
    const queue = script[`${method} ${url}`];
    const r = queue?.shift();
    if (!r) throw new Error(`unexpected ${method} ${url}`);
    if (r instanceof Error) throw r;
    return new Response(JSON.stringify(r.json ?? {}), {
      status: r.status ?? 200,
      headers: { 'Content-Type': 'application/json', ...r.headers },
    });
  };
  return { calls, fetch: f as unknown as typeof fetch };
}

const csrf = (token: string, stage = 'anonymous'): Reply => ({ json: { csrf: token, stage } });

afterEach(() => {
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe('admin API client: CSRF token', () => {
  it('fetches the token before the first mutation and sends it as X-CSRF-Token', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('tok-1')],
      'POST /api/admin/login': [{ json: { stage: 'full', csrf: 'tok-2', must_change_password: false } }],
    });
    const c = createClient({ fetch: f.fetch });
    const res = await c.post<{ stage: string }>('login', { username: 'a', password: 'b' });
    expect(res.stage).toBe('full');
    expect(f.calls.map((x) => `${x.method} ${x.url}`)).toEqual(['GET /api/admin/csrf', 'POST /api/admin/login']);
    const post = f.calls[1];
    expect(post.headers['X-CSRF-Token']).toBe('tok-1');
    expect(post.headers['Content-Type']).toBe('application/json');
    expect(post.body).toBe('{"username":"a","password":"b"}');
    expect(f.calls.every((x) => x.credentials === 'same-origin')).toBe(true);
  });

  it('takes the rotated token from a response and uses it for the next mutation', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('tok-1')],
      'POST /api/admin/login': [{ json: { stage: 'full', csrf: 'tok-2' } }],
      'POST /api/admin/sessions/logout-others': [{ json: { ended: 0 } }],
    });
    const c = createClient({ fetch: f.fetch });
    await c.post('login', { username: 'a', password: 'b' });
    await c.post('sessions/logout-others');
    expect(f.calls[2].headers['X-CSRF-Token']).toBe('tok-2');
    expect(f.calls[2].body).toBeUndefined();
    expect(c.stage).toBe('full');
  });

  it('sends the token on every non-GET method and never on GET', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('tok', 'full')],
      'GET /api/admin/me': [{ json: { username: 'a' } }],
      'PUT /api/admin/x': [{ json: {} }],
      'PATCH /api/admin/x': [{ json: {} }],
      'DELETE /api/admin/x': [{ json: {} }],
    });
    const c = createClient({ fetch: f.fetch });
    expect(await c.start()).toBe('full');
    await c.get('me');
    await c.request('PUT', 'x', { a: 1 });
    await c.request('PATCH', 'x', { a: 1 });
    await c.request('DELETE', 'x');
    for (const call of f.calls) {
      if (call.method === 'GET') expect(call.headers['X-CSRF-Token']).toBeUndefined();
      else expect(call.headers['X-CSRF-Token']).toBe('tok');
    }
  });

  it('keeps the token out of web storage, cookies and the URL', async () => {
    const store = () => {
      const m = new Map<string, string>();
      return {
        m,
        setItem: vi.fn((k: string, v: string) => void m.set(k, v)),
        getItem: (k: string) => m.get(k) ?? null,
        removeItem: (k: string) => void m.delete(k),
      };
    };
    const local = store();
    const session = store();
    const doc = { cookie: '' };
    vi.stubGlobal('localStorage', local);
    vi.stubGlobal('sessionStorage', session);
    vi.stubGlobal('document', doc);
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('secret-token-1')],
      'POST /api/admin/login': [{ json: { stage: 'full', csrf: 'secret-token-2' } }],
      'GET /api/admin/me': [{ json: { username: 'a' } }],
    });
    const c = createClient({ fetch: f.fetch });
    await c.post('login', { username: 'a', password: 'pw' });
    await c.get('me');
    expect(local.setItem).not.toHaveBeenCalled();
    expect(session.setItem).not.toHaveBeenCalled();
    expect(doc.cookie).toBe('');
    expect(f.calls.some((x) => x.url.includes('secret-token'))).toBe(false);
    // Nothing enumerable on the client object carries it either.
    expect(JSON.stringify(c)).not.toContain('secret-token');
  });

  it('after a rejected token it fetches a fresh one and repeats the request once', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('old'), csrf('new')],
      'POST /api/admin/login': [
        { status: 403, json: { error: 'forbidden' } },
        { json: { stage: 'full', csrf: 'x' } },
      ],
    });
    const c = createClient({ fetch: f.fetch });
    await c.post('login', { username: 'a', password: 'b' });
    expect(f.calls.map((x) => `${x.method} ${x.headers['X-CSRF-Token'] ?? '-'}`)).toEqual([
      'GET -',
      'POST old',
      'GET -',
      'POST new',
    ]);
  });

  it('a second rejection is an error, not a loop', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('a'), csrf('b')],
      'POST /api/admin/login': [
        { status: 403, json: { error: 'forbidden' } },
        { status: 403, json: { error: 'forbidden' } },
      ],
    });
    const c = createClient({ fetch: f.fetch });
    await expect(c.post('login', {})).rejects.toMatchObject({ kind: 'forbidden', status: 403 });
    expect(f.calls).toHaveLength(4);
  });
});

describe('admin API client: session loss', () => {
  it('a 401 on a read calls onUnauthorized and forgets the token', async () => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t', 'full'), csrf('fresh')],
      'GET /api/admin/me': [{ status: 401, json: { error: 'unauthorized' } }],
      'POST /api/admin/login': [{ json: { stage: 'full', csrf: 'x' } }],
    });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    await c.start();
    await expect(c.get('me')).rejects.toMatchObject({ kind: 'unauthorized', status: 401 });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(c.stage).toBe('anonymous');
    // The next mutation starts from a fresh token, not the dead session's.
    await c.post('login', {});
    expect(f.calls.at(-1)!.headers['X-CSRF-Token']).toBe('fresh');
  });

  it('wrong credentials (401 "invalid credentials") are not a session loss', async () => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t')],
      'POST /api/admin/login': [{ status: 401, json: { error: 'invalid credentials' } }],
    });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    const err = await c.post('login', { username: 'a', password: 'b' }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    expect((err as ApiError).kind).toBe('credentials');
    expect(onUnauthorized).not.toHaveBeenCalled();
  });

  it('an expired session on a mutation (403, then an anonymous token) is a session loss without a retry', async () => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t', 'full'), csrf('anon', 'anonymous')],
      'POST /api/admin/sessions/logout-others': [{ status: 403, json: { error: 'forbidden' } }],
    });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    await c.start();
    await expect(c.post('sessions/logout-others')).rejects.toMatchObject({ kind: 'unauthorized' });
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(f.calls.filter((x) => x.method === 'POST')).toHaveLength(1);
  });

  it('403 with must_change_password calls onMustChange', async () => {
    const onMustChange = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t', 'full')],
      'POST /api/admin/totp/enrol/start': [
        { status: 403, json: { error: 'password change required', must_change_password: true } },
      ],
    });
    const c = createClient({ fetch: f.fetch, onMustChange });
    await c.start();
    await expect(c.post('totp/enrol/start', { password: 'x' })).rejects.toMatchObject({ kind: 'must_change' });
    expect(onMustChange).toHaveBeenCalledTimes(1);
    expect(f.calls).toHaveLength(2); // no token refresh, no retry
  });

  it('forget() drops the token and the stage', async () => {
    const f = fakeFetch({ 'GET /api/admin/csrf': [csrf('t', 'full'), csrf('u')], 'POST /api/admin/x': [{ json: {} }] });
    const c = createClient({ fetch: f.fetch });
    await c.start();
    c.forget();
    expect(c.stage).toBe('anonymous');
    await c.post('x');
    expect(f.calls.at(-1)!.headers['X-CSRF-Token']).toBe('u');
  });
});

describe('admin API client: a refreshed token and the account behind it', () => {
  const me = (username: string): Reply => ({ json: { username, must_change_password: false, totp_enabled: false } });
  const refused: Reply = { status: 403, json: { error: 'forbidden' } };

  it('repeats the mutation when the session still belongs to the same user', async () => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t1', 'full'), csrf('t2', 'full')],
      'GET /api/admin/me': [me('alice'), me('alice')],
      'POST /api/admin/servers': [refused, { json: { id: 7 } }],
    });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    await c.start();
    await c.get('me');
    expect(await c.post('servers', { host: 'a' })).toEqual({ id: 7 });
    expect(f.calls.map((x) => `${x.method} ${x.url.replace('/api/admin/', '')}`)).toEqual([
      'GET csrf',
      'GET me',
      'POST servers',
      'GET csrf',
      'GET me',
      'POST servers',
    ]);
    expect(f.calls.at(-1)!.headers['X-CSRF-Token']).toBe('t2');
    expect(onUnauthorized).not.toHaveBeenCalled();
  });

  it('does not repeat it as another user: that is a session loss', async () => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t1', 'full'), csrf('t2', 'full')],
      'GET /api/admin/me': [me('alice'), me('bob')],
      'POST /api/admin/servers': [refused],
    });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    await c.start();
    await c.get('me');
    await expect(c.post('servers', { host: 'a' })).rejects.toMatchObject({ kind: 'unauthorized' });
    expect(f.calls.filter((x) => x.method === 'POST')).toHaveLength(1);
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(c.stage).toBe('anonymous');
  });

  it('nor when the account cannot be read after the refresh', async () => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t1', 'full'), csrf('t2', 'full')],
      'GET /api/admin/me': [me('alice'), { status: 500, json: { error: 'internal error' } }],
      'POST /api/admin/servers': [refused],
    });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    await c.start();
    await c.get('me');
    await expect(c.post('servers', {})).rejects.toMatchObject({ kind: 'server' });
    expect(f.calls.filter((x) => x.method === 'POST')).toHaveLength(1);
  });
});

describe('admin API client: response bodies', () => {
  it('takes token and stage from the authentication endpoints only', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('good', 'full')],
      'POST /api/admin/servers': [{ json: { csrf: 'planted', stage: 'anonymous', label: 'x' } }],
      'GET /api/admin/audit': [{ json: { csrf: 'planted-2', stage: 'totp' } }],
      'POST /api/admin/change-password': [{ json: { csrf: 'rotated' } }],
      'DELETE /api/admin/servers/1': [{ json: {} }, { json: {} }],
    });
    const c = createClient({ fetch: f.fetch });
    await c.start();
    await c.post('servers', { label: 'x' });
    await c.get('audit');
    expect(c.stage).toBe('full');
    await c.request('DELETE', 'servers/1');
    expect(f.calls.at(-1)!.headers['X-CSRF-Token']).toBe('good');
    // A rotation by an authentication endpoint is taken.
    await c.post('change-password', { current_password: 'a', new_password: 'b' });
    await c.request('DELETE', 'servers/1');
    expect(f.calls.at(-1)!.headers['X-CSRF-Token']).toBe('rotated');
  });

  it('returns the body as it is: arrays as arrays, values as values', async () => {
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t', 'full')],
      'GET /api/admin/servers': [{ json: [{ id: 1 }, { id: 2 }] }],
      'GET /api/admin/count': [{ json: 3 }],
    });
    const c = createClient({ fetch: f.fetch });
    await c.start();
    const list = await c.get<{ id: number }[]>('servers');
    expect(Array.isArray(list)).toBe(true);
    expect(list).toEqual([{ id: 1 }, { id: 2 }]);
    expect(await c.get<number>('count')).toBe(3);
  });
});

describe('admin API client: errors', () => {
  const one = async (reply: Reply) => {
    const f = fakeFetch({ 'GET /api/admin/csrf': [csrf('t')], 'POST /api/admin/change-password': [reply] });
    const c = createClient({ fetch: f.fetch });
    return (await c.post('change-password', { current_password: 'a', new_password: 'b' }).catch((e: unknown) => e)) as ApiError;
  };

  it("passes the server's policy reason on", async () => {
    const e = await one({
      status: 400,
      json: { error: 'password rejected', code: 'too_short', reason: 'the password must have at least 15 characters' },
    });
    expect(e.kind).toBe('policy');
    expect(e.code).toBe('too_short');
    expect(e.message).toBe('The password must have at least 15 characters.');
  });

  it('reports rate limiting with the Retry-After seconds', async () => {
    const e = await one({ status: 429, json: { error: 'too many requests' }, headers: { 'Retry-After': '6' } });
    expect(e.kind).toBe('rate_limited');
    expect(e.retryAfterS).toBe(6);
    expect(e.message).toContain('6 s');
  });

  it('maps conflicts, bad requests, server and network errors', async () => {
    expect(await one({ status: 409, json: { error: 'two-factor authentication is already enabled' } })).toMatchObject({
      kind: 'conflict',
      message: 'Two-factor authentication is already enabled.',
    });
    expect(await one({ status: 400, json: { error: 'no enrolment in progress; start again' } })).toMatchObject({
      kind: 'invalid',
      message: 'No enrolment in progress; start again.',
    });
    expect((await one({ status: 500, json: { error: 'internal error' } })).kind).toBe('server');
    expect((await one(new TypeError('fetch failed'))).kind).toBe('network');
  });

  it('never puts request data into an error or the console', async () => {
    const spies = (['log', 'info', 'warn', 'error', 'debug'] as const).map((m) =>
      vi.spyOn(console, m).mockImplementation(() => {}),
    );
    const f = fakeFetch({
      'GET /api/admin/csrf': [csrf('t')],
      'POST /api/admin/login': [
        { status: 401, json: { error: 'invalid credentials' } },
        { status: 500, json: { error: 'internal error' } },
        new TypeError('fetch failed'),
      ],
    });
    const c = createClient({ fetch: f.fetch });
    for (let i = 0; i < 3; i++) {
      const e = (await c.post('login', { username: 'u', password: 'hunter2-secret' }).catch((x: unknown) => x)) as ApiError;
      expect(`${e.message} ${e.stack} ${JSON.stringify(e)}`).not.toContain('hunter2-secret');
    }
    for (const s of spies) expect(s).not.toHaveBeenCalled();
  });
});

describe('admin API client: management endpoint errors', () => {
  const one = async (reply: Reply, method = 'POST') => {
    const f = fakeFetch({ 'GET /api/admin/csrf': [csrf('t', 'full')], [`${method} /api/admin/servers`]: [reply] });
    const c = createClient({ fetch: f.fetch });
    await c.start();
    return (await c.request(method, 'servers', method === 'GET' ? undefined : {}).catch((e: unknown) => e)) as ApiError;
  };

  it('a validation error carries the messages by field', async () => {
    const e = await one({
      status: 400,
      json: { error: 'validation failed', code: 'validation', fields: { host: 'must not be empty' } },
    });
    expect(e.kind).toBe('validation');
    expect(e.fields).toEqual({ host: 'must not be empty' });
    expect(e.message).toBe('Host: must not be empty.');
  });

  it('a conflict carries its code and the body (the retention preview)', async () => {
    const e = await one({
      status: 409,
      json: { error: 'this change deletes data and needs confirmation', code: 'confirm_required', preview: { rows_up_to: 5 } },
    });
    expect(e).toMatchObject({ kind: 'conflict', code: 'confirm_required' });
    expect(e.body).toMatchObject({ preview: { rows_up_to: 5 } });
    expect((await one({ status: 409, json: { error: 'not allowed on your own account', code: 'self' } })).message).toBe(
      'Not allowed on your own account.',
    );
  });

  it('a cooldown is told in the server\'s words with the wait', async () => {
    const e = await one({
      status: 429,
      json: { error: 'this server was tested a moment ago; try again shortly', code: 'cooldown' },
      headers: { 'Retry-After': '7' },
    });
    expect(e).toMatchObject({ kind: 'rate_limited', code: 'cooldown', retryAfterS: 7 });
    expect(e.message).toBe('This server was tested a moment ago; try again shortly (in 7 s).');
  });

  it('a stopped operation (503) and an internal error with its reference', async () => {
    const t = await one({ status: 503, json: { error: 'the operation took too long and was stopped', code: 'timeout' } });
    expect(t).toMatchObject({ kind: 'timeout', message: 'The operation took too long and was stopped.' });
    const i = await one({ status: 500, json: { error: 'internal error', code: 'internal', id: 'ab12cd' } });
    expect(i.kind).toBe('server');
    expect(i.message).toBe('The server reported an error. Reference: ab12cd');
  });

  it('a half-finished sign-in (403 pre_auth) is a session loss, on reads and on mutations', async () => {
    for (const method of ['GET', 'POST']) {
      const onUnauthorized = vi.fn();
      const f = fakeFetch({
        'GET /api/admin/csrf': [csrf('t', 'full'), csrf('t2', 'totp')],
        [`${method} /api/admin/servers`]: [
          { status: 403, json: { error: 'authentication incomplete', code: 'pre_auth', stage: 'totp' } },
        ],
      });
      const c = createClient({ fetch: f.fetch, onUnauthorized });
      await c.start();
      const e = (await c.request(method, 'servers').catch((x: unknown) => x)) as ApiError;
      expect(e.kind).toBe('unauthorized');
      expect(onUnauthorized).toHaveBeenCalledTimes(1);
      expect(f.calls.filter((x) => x.url.endsWith('/servers'))).toHaveLength(1);
    }
  });

  it('takes a longer time limit for one request', async () => {
    vi.useFakeTimers();
    try {
      let aborted = false;
      const slow = ((_url: string, init: RequestInit = {}) =>
        new Promise((_resolve, reject) => {
          init.signal?.addEventListener('abort', () => {
            aborted = true;
            reject(new DOMException('aborted', 'AbortError'));
          });
        })) as unknown as typeof fetch;
      const c = createClient({ fetch: slow, timeoutMs: 1000 });
      const p = c.get('servers/1/test', { timeoutMs: 60_000 }).catch((e: unknown) => e);
      await vi.advanceTimersByTimeAsync(30_000);
      expect(aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(31_000);
      expect(aborted).toBe(true);
      expect(((await p) as ApiError).kind).toBe('network');
    } finally {
      vi.useRealTimers();
    }
  });
});

describe('admin API client: error codes', () => {
  const call = async (method: string, reply: Reply, more: Record<string, Reply[]> = {}) => {
    const onUnauthorized = vi.fn();
    const f = fakeFetch({ 'GET /api/admin/csrf': [csrf('t', 'full'), csrf('t2', 'full')], [`${method} /api/admin/users`]: [reply], ...more });
    const c = createClient({ fetch: f.fetch, onUnauthorized });
    await c.start();
    const e = (await c.request(method, 'users', method === 'GET' ? undefined : {}).catch((x: unknown) => x)) as ApiError;
    return { e, f, onUnauthorized, c };
  };

  it('401 invalid_credentials from a re-authentication prompt is not a session loss, on any endpoint', async () => {
    const { e, onUnauthorized, c, f } = await call('POST', { status: 401, json: { error: 'invalid credentials', code: 'invalid_credentials' } });
    expect(e.kind).toBe('credentials');
    expect(onUnauthorized).not.toHaveBeenCalled();
    expect(c.stage).toBe('full');
    expect(f.calls.filter((x) => x.method === 'POST')).toHaveLength(1);
    // By its code alone, whatever the text says.
    const other = await call('POST', { status: 401, json: { error: 'nope', code: 'invalid_credentials' } });
    expect(other.e.kind).toBe('credentials');
    expect(other.onUnauthorized).not.toHaveBeenCalled();
  });

  it('401 unauthorized is a session loss', async () => {
    const { e, onUnauthorized } = await call('GET', { status: 401, json: { error: 'unauthorized', code: 'unauthorized' } });
    expect(e.kind).toBe('unauthorized');
    expect(onUnauthorized).toHaveBeenCalledTimes(1);
  });

  it('403 csrf starts the token refresh; any other 403 does not', async () => {
    const refreshed = await call(
      'POST',
      { status: 403, json: { error: 'forbidden', code: 'csrf' } },
      { 'POST /api/admin/users': [{ status: 403, json: { error: 'forbidden', code: 'csrf' } }, { json: { id: 1 } }] },
    );
    expect(refreshed.f.calls.filter((x) => x.url.endsWith('/csrf'))).toHaveLength(2);
    const plain = await call('POST', { status: 403, json: { error: 'forbidden', code: 'forbidden' } });
    expect(plain.e).toMatchObject({ kind: 'forbidden', status: 403 });
    expect(plain.f.calls.filter((x) => x.url.endsWith('/csrf'))).toHaveLength(1);
    expect(plain.f.calls.filter((x) => x.method === 'POST')).toHaveLength(1);
  });

  it('400 bad_request is not taken for a password policy answer', async () => {
    const { e } = await call('POST', { status: 400, json: { error: 'bad request', code: 'bad_request' } });
    expect(e.kind).toBe('invalid');
    const policy = await call('POST', { status: 400, json: { error: 'password rejected', code: 'too_short', reason: 'too short' } });
    expect(policy.e).toMatchObject({ kind: 'policy', code: 'too_short', message: 'Too short.' });
  });

  it('a validation error lists every field', async () => {
    const { e } = await call('POST', {
      status: 400,
      json: { error: 'validation failed', code: 'validation', fields: { host: 'must not be empty', port: 'must be 1 to 65535', label: 'must not be empty' } },
    });
    expect(e.fields).toEqual({ host: 'must not be empty', port: 'must be 1 to 65535', label: 'must not be empty' });
  });

  it('409 version_mismatch keeps its code and is never repeated', async () => {
    const { e, f } = await call('PATCH', { status: 409, json: { error: 'the server was changed meanwhile', code: 'version_mismatch' } });
    expect(e).toMatchObject({ kind: 'conflict', code: 'version_mismatch' });
    expect(f.calls.filter((x) => x.method === 'PATCH')).toHaveLength(1);
  });

  it('a 500 names its reference, from the body or the X-Request-ID header', async () => {
    const body = await call('POST', { status: 500, json: { error: 'internal error', code: 'internal', id: 'req-abc' } });
    expect(body.e.message).toBe('The server reported an error. Reference: req-abc');
    expect(body.e.requestId).toBe('req-abc');
    const header = await call('POST', { status: 500, json: { error: 'internal error', code: 'internal' }, headers: { 'X-Request-ID': 'req-hdr' } });
    expect(header.e.message).toBe('The server reported an error. Reference: req-hdr');
    const none = await call('POST', { status: 502, json: {} });
    expect(none.e.message).toBe('The server reported an error. Try again.');
  });
});

describe('admin API client: request ids and named server failures', () => {
  const post = async (reply: Reply) => {
    const f = fakeFetch({ 'GET /api/admin/csrf': [csrf('t', 'full')], 'POST /api/admin/retention': [reply] });
    const c = createClient({ fetch: f.fetch });
    await c.start();
    return (await c.post('retention', {}).catch((e: unknown) => e)) as ApiError;
  };

  it('a 500 with its own code keeps the server\'s words, with the reference', async () => {
    const e = await post({
      status: 500,
      json: { error: 'the retention change failed and could not be undone; setting and policies may differ', code: 'retention_inconsistent', id: 'rid-77' },
    });
    expect(e).toMatchObject({ kind: 'server', code: 'retention_inconsistent', requestId: 'rid-77' });
    expect(e.message).toBe('The retention change failed and could not be undone; setting and policies may differ. Reference: rid-77');
  });

  it('any refused mutation carries the request id of its X-Request-ID header', async () => {
    const e = await post({
      status: 409,
      json: { error: 'another retention change is running', code: 'conflict' },
      headers: { 'X-Request-ID': 'rid-9' },
    });
    expect(e).toMatchObject({ kind: 'conflict', message: 'Another retention change is running.', requestId: 'rid-9' });
    const none = await post({ status: 409, json: { error: 'x', code: 'conflict' } });
    expect(none.requestId).toBeUndefined();
  });
});

describe('admin API client: no answer in time', () => {
  /** A fetch that answers the CSRF request and never answers anything else, but honours the abort. */
  const hanging = () => {
    const sent: string[] = [];
    const f = ((url: string, init: RequestInit = {}) => {
      if (url.endsWith('/csrf')) return Promise.resolve(new Response(JSON.stringify({ csrf: 't', stage: 'full' })));
      sent.push(`${init.method ?? 'GET'} ${url}`);
      return new Promise((_resolve, reject) => {
        init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')));
      });
    }) as unknown as typeof fetch;
    return { f, sent };
  };

  it('a change that got no answer is not called unreachable: it may still be running', async () => {
    vi.useFakeTimers();
    try {
      const { f, sent } = hanging();
      const c = createClient({ fetch: f });
      await c.start();
      const p = c.post('retention', { series: 'x' }).catch((e: unknown) => e);
      await vi.advanceTimersByTimeAsync(29_000);
      expect(sent).toHaveLength(1); // still waiting: a change gets 30 s by default
      await vi.advanceTimersByTimeAsync(2_000);
      const e = (await p) as ApiError;
      expect(e.kind).toBe('no_answer');
      expect(e.message).toBe('No answer yet. The change may still be running; reload to see the current state.');
      expect(sent).toHaveLength(1); // and it is not sent again
    } finally {
      vi.useRealTimers();
    }
  });

  it('holds for every method that changes something, with a per-request limit too', async () => {
    vi.useFakeTimers();
    try {
      for (const method of ['PUT', 'PATCH', 'DELETE', 'POST']) {
        const { f } = hanging();
        const c = createClient({ fetch: f });
        await c.start();
        const p = c.request(method, 'servers/1', method === 'DELETE' ? undefined : {}, { timeoutMs: 200_000 }).catch((e: unknown) => e);
        await vi.advanceTimersByTimeAsync(199_000);
        await vi.advanceTimersByTimeAsync(2_000);
        expect(((await p) as ApiError).kind, method).toBe('no_answer');
      }
    } finally {
      vi.useRealTimers();
    }
  });

  it('a read that got no answer says so, and a connection that failed is still "could not be reached"', async () => {
    vi.useFakeTimers();
    try {
      const { f } = hanging();
      const c = createClient({ fetch: f });
      const p = c.get('servers').catch((e: unknown) => e);
      await vi.advanceTimersByTimeAsync(21_000);
      const e = (await p) as ApiError;
      expect(e.kind).toBe('network');
      expect(e.message).toBe('The server did not answer in time. Try again.');
    } finally {
      vi.useRealTimers();
    }
    const down = (async (url: string) => {
      if (url.endsWith('/csrf')) return new Response(JSON.stringify({ csrf: 't', stage: 'full' }));
      throw new TypeError('fetch failed');
    }) as unknown as typeof fetch;
    const c = createClient({ fetch: down });
    const e = (await c.post('servers', {}).catch((x: unknown) => x)) as ApiError;
    expect(e.kind).toBe('network');
    expect(e.message).toContain('could not be reached');
  });
});
