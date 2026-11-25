// Client for the admin JSON API (/api/admin/, internal/admin).
//
// Rules it keeps:
//   - The CSRF token lives in this module's closure only: never in web
//     storage, a cookie, the URL or on the client object.
//   - Every request other than GET carries it as X-CSRF-Token. The first
//     token comes from GET /api/admin/csrf; the authentication endpoints
//     that rotate the session hand out the new one (field "csrf"). Token
//     and stage are read from those endpoints only (AUTH_PATHS), never
//     from any other response.
//   - Requests are same-origin with credentials (the session cookie is
//     HttpOnly; script never sees it).
//   - A lost session is reported through onUnauthorized, so the app can
//     show the login view. The server answers a read without a session
//     with 401, and a mutation with 403 (its CSRF layer runs first, and
//     without a session there is no token to match): after such a 403 the
//     client asks for a fresh token and looks at the stage that comes with
//     it. Still the same stage: the token was merely stale, and the request
//     is repeated once. Dropped to anonymous: the session is gone. Before
//     a repeat in a signed-in session the account is read again: if it is
//     not the user this tab was working as (another tab signed in as
//     someone else meanwhile), nothing is repeated and the session counts
//     as lost.
//   - A successful response's body is returned as the server sent it: an
//     object, an array or a plain value.
//   - Nothing from a request body ever goes into an error or the console.
//   - A request that gets no answer within its time limit is given up. For a
//     read that is "did not answer in time". For a change it is never worded
//     as an unreachable server: the server works on a change detached from
//     the client and may well finish it, so the error (kind "no_answer")
//     says that it may still be running. It is not sent again.

export type Stage = 'anonymous' | 'totp' | 'full';

export type ErrorKind =
  | 'credentials' // wrong password or code (the server never says which)
  | 'unauthorized' // no session, or it has ended
  | 'must_change' // the password must be changed first
  | 'forbidden'
  | 'policy' // the server refused a new password; message is its reason
  | 'validation' // refused input; fields has the server's message per field
  | 'rate_limited' // too many attempts, or a cooldown (code "cooldown")
  | 'conflict' // code says which: conflict, confirm_required, busy, self
  | 'timeout' // the server stopped an operation that took too long (503)
  | 'invalid'
  | 'not_found'
  | 'server'
  | 'no_answer' // a change was sent and no answer came in time: it may still be running
  | 'network';

export class ApiError extends Error {
  /** The server's code: a policy code ("too_short") or an error code ("confirm_required", "self", "cooldown"). */
  readonly code?: string;
  /** Seconds to wait for kind "rate_limited". */
  readonly retryAfterS?: number;
  /** For kind "validation": the server's message per input field ("host", "limits.offset_ns", "snmp.community"). */
  readonly fields?: Readonly<Record<string, string>>;
  /** The error response's body, for the extras some errors carry (the retention preview). */
  readonly body?: Readonly<Record<string, unknown>>;
  /** The server's id of the failed request (X-Request-ID; also in its log and the audit log). */
  readonly requestId?: string;

  constructor(
    readonly kind: ErrorKind,
    readonly status: number,
    message: string,
    extra: {
      code?: string;
      retryAfterS?: number;
      fields?: Record<string, string>;
      body?: Record<string, unknown>;
      requestId?: string;
    } = {},
  ) {
    super(message);
    this.name = 'ApiError';
    this.code = extra.code;
    this.retryAfterS = extra.retryAfterS;
    this.fields = extra.fields;
    this.body = extra.body;
    this.requestId = extra.requestId;
  }
}

export interface ClientOptions {
  /** Defaults to the global fetch. */
  fetch?: typeof fetch;
  /** The session is gone (or there never was one). */
  onUnauthorized?: () => void;
  /** The server refuses everything until the password is changed. */
  onMustChange?: () => void;
  timeoutMs?: number;
}

/** Per-request settings. */
export interface RequestOptions {
  /** A longer (or shorter) time limit than the client's, e.g. for "test now". */
  timeoutMs?: number;
}

export interface AdminClient {
  /** The session stage as last reported by the server. */
  readonly stage: Stage;
  /** Fetches a CSRF token and reports the session stage. Call once at start. */
  start(): Promise<Stage>;
  /** GET /api/admin/<path>. */
  get<T>(path: string, opts?: RequestOptions): Promise<T>;
  /** POST /api/admin/<path> with an optional JSON body. */
  post<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
  /** Any method; everything but GET carries the CSRF token. */
  request<T>(method: string, path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
  /** Drops the token and the stage (after logout). */
  forget(): void;
}

const BASE = '/api/admin/';

/**
 * The endpoints whose responses may carry a CSRF token ("csrf") or the
 * session stage ("stage"). Nothing else is believed about either.
 */
const AUTH_PATHS: ReadonlySet<string> = new Set([
  'csrf',
  'login',
  'login/totp',
  'login/recovery',
  'change-password',
  'totp/enrol/confirm',
  'totp/disable',
]);
/** The endpoint that says whose session this is. */
const ME = 'me';
const INVALID_CREDENTIALS = 'invalid credentials';

type Json = Record<string, unknown>;

/** A body as an object for looking at its fields; {} for anything else. */
function asRecord(data: unknown): Json {
  return data !== null && typeof data === 'object' && !Array.isArray(data) ? (data as Json) : {};
}

function isStage(v: unknown): v is Stage {
  return v === 'anonymous' || v === 'totp' || v === 'full';
}

function retryAfter(res: Response): number {
  const n = Number(res.headers.get('Retry-After'));
  return Number.isFinite(n) && n > 0 ? Math.ceil(n) : 10;
}

function serverText(body: Json, fallback: string): string {
  return typeof body.error === 'string' && body.error !== '' ? body.error : fallback;
}

/** A server text as a sentence: capital first letter, full stop. */
function sentence(s: string): string {
  const t = s.charAt(0).toUpperCase() + s.slice(1);
  return /[.!?]$/.test(t) ? t : `${t}.`;
}

/** The server's id of a request: the body's "id" (500s) or the X-Request-ID header (mutations). */
function requestIdOf(res: Response, body: Json): string {
  return typeof body.id === 'string' && body.id !== '' ? body.id : (res.headers.get('X-Request-ID') ?? '');
}

/** err with the request id of its response, when there is one. */
function withRequestId(err: ApiError, res: Response, body: Json): ApiError {
  const id = requestIdOf(res, body);
  if (id === '' || err.requestId) return err;
  return new ApiError(err.kind, err.status, err.message, {
    code: err.code,
    retryAfterS: err.retryAfterS,
    fields: err.fields ? { ...err.fields } : undefined,
    body: err.body ? { ...err.body } : undefined,
    requestId: id,
  });
}

/** The error for a failed response. 401 and 403 are refined by the caller. */
function toError(res: Response, body: Json): ApiError {
  switch (res.status) {
    case 400:
      if (body.code === 'validation') {
        const fields: Record<string, string> = {};
        for (const [k, v] of Object.entries(asRecord(body.fields))) if (typeof v === 'string') fields[k] = v;
        const [first] = Object.entries(fields);
        const text = first ? `${first[0]}: ${first[1]}` : 'The input was not accepted.';
        return new ApiError('validation', 400, sentence(text), { code: 'validation', fields, body });
      }
      // A refused new password: its own codes ("too_short"), with the reason to show.
      if (typeof body.code === 'string' && typeof body.reason === 'string') {
        const reason = typeof body.reason === 'string' && body.reason !== '' ? body.reason : 'The password was not accepted.';
        return new ApiError('policy', 400, sentence(reason), { code: body.code });
      }
      // Fixed server texts such as "no enrolment in progress; start again".
      return new ApiError('invalid', 400, sentence(serverText(body, 'The request was not accepted.')));
    case 401:
      // Wrong password or code, at sign-in or at a prompt inside a session
      // (password change, two-factor, user management): never a session loss.
      return body.code === 'invalid_credentials' || body.error === INVALID_CREDENTIALS
        ? new ApiError('credentials', 401, 'Invalid credentials.', { code: 'invalid_credentials' })
        : new ApiError('unauthorized', 401, 'Your session has ended. Sign in again.');
    case 403:
      if (body.must_change_password === true) return new ApiError('must_change', 403, 'Change your password first.');
      // A session that is not (or no longer) fully signed in.
      if (body.code === 'pre_auth') return new ApiError('unauthorized', 403, 'Your session has ended. Sign in again.');
      return new ApiError('forbidden', 403, 'The request was refused.');
    case 404:
      return new ApiError('not_found', 404, 'Not found.');
    case 409:
      return new ApiError('conflict', 409, sentence(serverText(body, 'The request conflicts with the current state.')), {
        code: typeof body.code === 'string' ? body.code : undefined,
        body,
      });
    case 429: {
      const s = retryAfter(res);
      if (body.code === 'cooldown') {
        const text = sentence(serverText(body, 'Try again shortly')).replace(/\.$/, '');
        return new ApiError('rate_limited', 429, `${text} (in ${s} s).`, { code: 'cooldown', retryAfterS: s });
      }
      return new ApiError('rate_limited', 429, `Too many attempts. Try again in ${s} s.`, { retryAfterS: s });
    }
    case 503:
      if (body.code === 'timeout') {
        return new ApiError('timeout', 503, sentence(serverText(body, 'The operation took too long and was stopped')), {
          code: 'timeout',
        });
      }
      break;
  }
  if (res.status >= 500) {
    // The reference is the request id: the server's log line and the audit
    // entries of this request carry the same one.
    const id = requestIdOf(res, body);
    // A failure the server names (anything but the generic "internal") is
    // told in its own words: it says what state things are in.
    const named = typeof body.code === 'string' && body.code !== 'internal' && body.code !== 'timeout';
    const text = named ? sentence(serverText(body, 'The server reported an error')) : 'The server reported an error.';
    const extra = { code: named ? (body.code as string) : undefined, requestId: id || undefined };
    return id !== ''
      ? new ApiError('server', res.status, `${text} Reference: ${id}`, extra)
      : new ApiError('server', res.status, named ? text : 'The server reported an error. Try again.', extra);
  }
  return new ApiError('invalid', res.status, serverText(body, 'The request was not accepted.'));
}

export function createClient(opts: ClientOptions = {}): AdminClient {
  // The only copy of the token. Not a property: nothing can read it off the
  // returned object, and it never leaves this closure except as a header.
  let token: string | null = null;
  let stage: Stage = 'anonymous';
  // The user this tab works as, from the last successful GET me.
  let user: string | null = null;
  // Time limits. The server gives an ordinary change 20 s plus 5 s for its
  // audit entry (internal/admin mutationTimeout, auditTimeout); the limit
  // for a change lies above that, so the client does not give up first.
  // Slower operations pass their own limit (RequestOptions.timeoutMs).
  const readTimeoutMs = opts.timeoutMs ?? 20_000;
  const changeTimeoutMs = opts.timeoutMs ?? 30_000;

  async function send(
    method: string,
    path: string,
    body: unknown,
    limit?: number,
  ): Promise<{ res: Response; data: unknown }> {
    const limitMs = limit ?? (method === 'GET' ? readTimeoutMs : changeTimeoutMs);
    let gaveUp = false;
    const doFetch = opts.fetch ?? fetch;
    const headers: Record<string, string> = { Accept: 'application/json' };
    if (method !== 'GET' && token !== null) headers['X-CSRF-Token'] = token;
    if (body !== undefined) headers['Content-Type'] = 'application/json';
    const ctl = new AbortController();
    const timer = setTimeout(() => {
      gaveUp = true;
      ctl.abort();
    }, limitMs);
    try {
      const res = await doFetch(BASE + path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        credentials: 'same-origin',
        cache: 'no-store',
        signal: ctl.signal,
      });
      let data: unknown = {};
      try {
        data = await res.json();
      } catch {
        // Not JSON (a proxy's error page): the status decides.
      }
      return { res, data };
    } catch {
      // The cause is dropped on purpose: nothing of the request is kept.
      if (gaveUp && method !== 'GET') {
        throw new ApiError('no_answer', 0, 'No answer yet. The change may still be running; reload to see the current state.');
      }
      if (gaveUp) throw new ApiError('network', 0, 'The server did not answer in time. Try again.');
      throw new ApiError('network', 0, 'The server could not be reached. Check the connection and try again.');
    } finally {
      clearTimeout(timer);
    }
  }

  /** Remembers what an authentication endpoint handed out; other paths teach nothing. */
  function learn(path: string, data: unknown): void {
    const json = asRecord(data);
    if (AUTH_PATHS.has(path)) {
      if (typeof json.csrf === 'string' && json.csrf !== '') token = json.csrf;
      if (isStage(json.stage)) stage = json.stage;
    } else if (path === ME && typeof json.username === 'string') {
      user = json.username;
    }
  }

  function forget(): void {
    token = null;
    stage = 'anonymous';
    user = null;
  }

  function lost(): ApiError {
    forget();
    opts.onUnauthorized?.();
    return new ApiError('unauthorized', 401, 'Your session has ended. Sign in again.');
  }

  async function start(): Promise<Stage> {
    const { res, data } = await send('GET', 'csrf', undefined);
    if (!res.ok) throw toError(res, asRecord(data));
    token = null;
    learn('csrf', data);
    if (token === null) throw new ApiError('server', res.status, 'The server reported an error. Try again.');
    return stage;
  }

  async function request<T>(method: string, path: string, body?: unknown, o: RequestOptions = {}): Promise<T> {
    const mutation = method !== 'GET';
    if (mutation && token === null) await start();
    let { res, data } = await send(method, path, body, o.timeoutMs);

    // The CSRF layer's refusal (code "csrf"; a body without a code is taken
    // for one too): a stale token, or no session any more. Other 403s are
    // answers in their own right.
    const refusal = asRecord(data);
    const csrfRefusal = refusal.code === 'csrf' || (typeof refusal.code !== 'string' && refusal.must_change_password !== true);
    if (mutation && res.status === 403 && csrfRefusal) {
      const before = stage;
      const was = user;
      await start();
      if (before !== 'anonymous' && stage !== before) throw lost();
      if (stage === 'full' && was !== null) {
        // Still signed in, but as whom? Never repeat a request as another user.
        const me = await send('GET', ME, undefined);
        if (me.res.status === 401) throw lost();
        if (!me.res.ok) throw toError(me.res, asRecord(me.data));
        if (asRecord(me.data).username !== was) throw lost();
      }
      ({ res, data } = await send(method, path, body, o.timeoutMs));
    }

    if (res.ok) {
      learn(path, data);
      return data as T;
    }
    const json = asRecord(data);
    const err = withRequestId(toError(res, json), res, json);
    if (err.kind === 'unauthorized') throw lost();
    if (err.kind === 'must_change') opts.onMustChange?.();
    throw err;
  }

  return {
    get stage() {
      return stage;
    },
    start,
    get: <T>(path: string, o?: RequestOptions) => request<T>('GET', path, undefined, o),
    post: <T>(path: string, body?: unknown, o?: RequestOptions) => request<T>('POST', path, body, o),
    request,
    forget,
  };
}
