import { describe, expect, it } from 'vitest';
import { ApiError } from './client';
import { SESSION_ENDED, SIGNED_OUT, SIGN_IN_EXPIRED, Session, errorText } from './session.svelte';

const down = (async () => {
  throw new TypeError('fetch failed');
}) as unknown as typeof fetch;

type Reply = { status?: number; json?: unknown };

/** A scripted server: "METHOD path" to a queue of replies. */
function server(script: Record<string, Reply[]>) {
  const calls: string[] = [];
  const bodies: string[] = [];
  const f = (async (url: string, init: RequestInit = {}) => {
    const key = `${init.method ?? 'GET'} ${url.replace('/api/admin/', '')}`;
    calls.push(key);
    if (typeof init.body === 'string') bodies.push(init.body);
    const r = script[key]?.shift();
    if (!r) throw new Error(`unexpected ${key}`);
    return new Response(JSON.stringify(r.json ?? {}), { status: r.status ?? 200 });
  }) as unknown as typeof fetch;
  return { calls, bodies, fetch: f };
}

const me = (over: Record<string, unknown> = {}) => ({
  json: { username: 'admin', must_change_password: false, totp_enabled: false, ...over },
});
const anon = { json: { csrf: 't0', stage: 'anonymous' } };

describe('Session.start', () => {
  it('without a session shows the login', async () => {
    const s = new Session(server({ 'GET csrf': [anon] }).fetch);
    await s.start();
    expect(s.phase).toBe('login');
    expect(s.me).toBeNull();
  });

  it('with a full session loads the account', async () => {
    const s = new Session(server({ 'GET csrf': [{ json: { csrf: 't', stage: 'full' } }], 'GET me': [me()] }).fetch);
    await s.start();
    expect(s.phase).toBe('ready');
    expect(s.me?.username).toBe('admin');
  });

  it('with a forced change pending goes to the change view', async () => {
    const s = new Session(
      server({ 'GET csrf': [{ json: { csrf: 't', stage: 'full' } }], 'GET me': [me({ must_change_password: true })] }).fetch,
    );
    await s.start();
    expect(s.phase).toBe('change');
  });

  it('half-way through a sign-in resumes at the code step', async () => {
    const s = new Session(server({ 'GET csrf': [{ json: { csrf: 't', stage: 'totp' } }] }).fetch);
    await s.start();
    expect(s.phase).toBe('totp');
  });

  it('tells a server that cannot be reached from one that refuses', async () => {
    const unreachable = new Session(down);
    await unreachable.start();
    expect(unreachable.phase).toBe('failed');
    expect(unreachable.failure).toContain('could not be reached');

    const refused = new Session(server({ 'GET csrf': [{ status: 403, json: { error: 'forbidden' } }] }).fetch);
    await refused.start();
    expect(refused.phase).toBe('failed');
    expect(refused.failure).toContain('refused');
    expect(refused.failure).not.toContain('could not be reached');

    const limited = new Session(server({ 'GET csrf': [{ status: 429, json: { error: 'too many requests' } }] }).fetch);
    await limited.start();
    expect(limited.failure).toContain('Too many attempts');

    const broken = new Session(server({ 'GET csrf': [{ status: 500, json: { error: 'internal error' } }] }).fetch);
    await broken.start();
    expect(broken.phase).toBe('failed');
    expect(broken.failure).toContain('HTTP 500');
  });
});

describe('sign-in steps', () => {
  it('password only: login, then the account', async () => {
    const srv = server({
      'GET csrf': [anon],
      'POST login': [{ json: { stage: 'full', csrf: 't1', must_change_password: false } }],
      'GET me': [me()],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await s.login('admin', 'pw');
    expect(s.phase).toBe('ready');
    expect(srv.calls).toEqual(['GET csrf', 'POST login', 'GET me']);
  });

  it('a bootstrap account lands on the forced change, and changing leads on', async () => {
    const srv = server({
      'GET csrf': [anon],
      'POST login': [{ json: { stage: 'full', csrf: 't1', must_change_password: true } }],
      'GET me': [me({ must_change_password: true }), me()],
      'POST change-password': [
        { status: 400, json: { error: 'password rejected', code: 'too_short', reason: 'too short' } },
        { json: { csrf: 't2' } },
      ],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await s.login('admin', 'initial');
    expect(s.phase).toBe('change');
    await expect(s.changePassword('initial', 'short')).rejects.toMatchObject({ kind: 'policy', message: 'Too short.' });
    expect(s.phase).toBe('change');
    await s.changePassword('initial', 'a much longer passphrase');
    expect(s.phase).toBe('ready');
    expect(s.notice).toContain('Password changed');
  });

  it('with two-factor: password, then code', async () => {
    const srv = server({
      'GET csrf': [anon],
      'POST login': [{ json: { stage: 'totp', csrf: 't1' } }],
      'POST login/totp': [{ status: 401, json: { error: 'invalid credentials' } }, { json: { stage: 'full', csrf: 't2' } }],
      'GET me': [me({ totp_enabled: true, recovery_codes_left: 10 })],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await s.login('admin', 'pw');
    expect(s.phase).toBe('totp');
    await expect(s.submitTotp('000000')).rejects.toMatchObject({ kind: 'credentials' });
    expect(s.phase).toBe('totp'); // a wrong code stays on the code step
    await s.submitTotp('123456');
    expect(s.phase).toBe('ready');
    expect(s.me?.totp_enabled).toBe(true);
  });

  it('a recovery code signs in and says how many are left', async () => {
    const srv = server({
      'GET csrf': [{ json: { csrf: 't', stage: 'totp' } }],
      'POST login/recovery': [{ json: { stage: 'full', csrf: 't2', recovery_codes_left: 9 } }],
      'GET me': [me({ totp_enabled: true, recovery_codes_left: 9 })],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await s.submitRecovery('abcd-efgh');
    expect(s.phase).toBe('ready');
    expect(s.notice).toBe('Recovery code used. 9 left.');
  });

  it('an expired half-way sign-in goes back to the password step and says why', async () => {
    const srv = server({
      'GET csrf': [{ json: { csrf: 't', stage: 'totp' } }, anon],
      'POST login/totp': [{ status: 403, json: { error: 'forbidden' } }],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await expect(s.submitTotp('123456')).rejects.toBeInstanceOf(ApiError);
    expect(s.phase).toBe('login');
    expect(s.notice).toBe(SIGN_IN_EXPIRED);
  });
});

describe('password change when the account cannot be read afterwards', () => {
  it('still counts as changed: no error, the forced change is over', async () => {
    const srv = server({
      'GET csrf': [{ json: { csrf: 't', stage: 'full' } }],
      'GET me': [me({ must_change_password: true }), { status: 500, json: { error: 'internal error' } }],
      'POST change-password': [{ json: { csrf: 't2' } }],
    });
    const s = new Session(srv.fetch);
    await s.start();
    expect(s.phase).toBe('change');
    await s.changePassword('old', 'a much longer passphrase');
    expect(s.phase).toBe('ready');
    expect(s.me?.must_change_password).toBe(false);
    expect(s.notice).toContain('Password changed');
  });

  it('and a session that ended meanwhile shows the login', async () => {
    const srv = server({
      'GET csrf': [{ json: { csrf: 't', stage: 'full' } }],
      'GET me': [me(), { status: 401, json: { error: 'unauthorized' } }],
      'POST change-password': [{ json: { csrf: 't2' } }],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await s.changePassword('old', 'a much longer passphrase');
    expect(s.phase).toBe('login');
    expect(s.notice).toBe(SESSION_ENDED);
  });
});

describe('session end', () => {
  const ready = async (extra: Record<string, Reply[]>) => {
    const srv = server({ 'GET csrf': [{ json: { csrf: 't', stage: 'full' } }, anon], 'GET me': [me()], ...extra });
    const s = new Session(srv.fetch);
    await s.start();
    return { s, srv };
  };

  it('a 401 on any later request shows the login with the reason', async () => {
    const { s } = await ready({ 'GET servers': [{ status: 401, json: { error: 'unauthorized' } }] });
    await expect(s.api.get('servers')).rejects.toMatchObject({ kind: 'unauthorized' });
    expect(s.phase).toBe('login');
    expect(s.me).toBeNull();
    expect(s.notice).toBe(SESSION_ENDED);
  });

  it('so does a mutation the server refuses for want of a session', async () => {
    const { s } = await ready({ 'POST sessions/logout-others': [{ status: 403, json: { error: 'forbidden' } }] });
    await expect(s.logoutOthers()).rejects.toMatchObject({ kind: 'unauthorized' });
    expect(s.phase).toBe('login');
    expect(s.notice).toBe(SESSION_ENDED);
  });

  it('a later 403 "password change required" switches to the change view', async () => {
    const { s } = await ready({
      'GET servers': [{ status: 403, json: { error: 'password change required', must_change_password: true } }],
    });
    await expect(s.api.get('servers')).rejects.toMatchObject({ kind: 'must_change' });
    expect(s.phase).toBe('change');
  });

  it('logout signs out here even when the request fails', async () => {
    const { s } = await ready({ 'POST logout': [{ status: 500, json: { error: 'internal error' } }] });
    await s.logout();
    expect(s.phase).toBe('login');
    expect(s.me).toBeNull();
    expect(s.notice).toBe(SIGNED_OUT);
    expect(s.api.stage).toBe('anonymous');
  });

  it('logout-others reports the number ended', async () => {
    const { s } = await ready({ 'POST sessions/logout-others': [{ json: { ended: 2 } }] });
    expect(await s.logoutOthers()).toBe(2);
    expect(s.phase).toBe('ready');
  });
});

describe('what the session keeps', () => {
  it('no password or code stays in its state', async () => {
    const srv = server({
      'GET csrf': [anon],
      'POST login': [{ json: { stage: 'totp', csrf: 'tok-1' } }],
      'POST login/totp': [{ json: { stage: 'full', csrf: 'tok-2' } }],
      'GET me': [me({ totp_enabled: true, recovery_codes_left: 10 })],
    });
    const s = new Session(srv.fetch);
    await s.start();
    await s.login('admin', 'the-password-typed');
    await s.submitTotp('654321');
    const dump = JSON.stringify({ phase: s.phase, me: s.me, notice: s.notice, api: s.api });
    for (const secret of ['the-password-typed', '654321', 'tok-1', 'tok-2']) expect(dump).not.toContain(secret);
    expect(srv.bodies).toEqual(['{"username":"admin","password":"the-password-typed"}', '{"code":"654321"}']);
  });
});

describe('errorText', () => {
  it('shows an API error as it is and hides anything else', () => {
    expect(errorText(new ApiError('credentials', 401, 'Invalid credentials.'))).toBe('Invalid credentials.');
    expect(errorText(new TypeError('boom'))).toBe('Something went wrong. Try again.');
  });
});
