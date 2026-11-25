// The admin session as the page knows it, and the sign-in steps. The state
// holds no secret: passwords and codes pass through the functions below and
// are not kept; the CSRF token stays inside the client (client.ts).

import { ApiError, createClient, type AdminClient } from './client';

export interface Me {
  username: string;
  must_change_password: boolean;
  totp_enabled: boolean;
  recovery_codes_left?: number;
}

/**
 * loading: asking the server where we stand. login / totp: the two sign-in
 * steps. change: signed in, but the password must be changed before anything
 * else. ready: signed in. failed: the server could not be asked.
 */
export type Phase = 'loading' | 'login' | 'totp' | 'change' | 'ready' | 'failed';

export const SESSION_ENDED = 'Your session has ended. Sign in again.';
export const SIGN_IN_EXPIRED = 'The sign-in took too long. Start again.';
export const SIGNED_OUT = 'You are signed out.';

interface LoginResponse {
  stage: 'totp' | 'full';
  must_change_password?: boolean;
  recovery_codes_left?: number;
}

export class Session {
  phase = $state<Phase>('loading');
  me = $state<Me | null>(null);
  /** A one-line message for the next view (why the login form is showing, or what just happened). */
  notice = $state<string | null>(null);
  /** Why phase is "failed": the server was unreachable, or it answered and refused. */
  failure = $state<string | null>(null);

  readonly api: AdminClient;

  constructor(fetcher?: typeof fetch) {
    this.api = createClient({
      fetch: fetcher,
      onUnauthorized: () => this.ended(),
      onMustChange: () => {
        if (this.phase === 'ready') this.phase = 'change';
      },
    });
  }

  /** The server says there is no session (any more). */
  private ended(): void {
    if (this.phase === 'totp') this.notice = SIGN_IN_EXPIRED;
    else if (this.phase === 'ready' || this.phase === 'change') this.notice = SESSION_ENDED;
    this.me = null;
    this.phase = 'login';
  }

  /** Finds out where we stand: signed in, half-way, or not at all. */
  async start(): Promise<void> {
    this.phase = 'loading';
    this.failure = null;
    try {
      const stage = await this.api.start();
      if (stage === 'full') await this.loadMe();
      else this.phase = stage === 'totp' ? 'totp' : 'login';
    } catch (e) {
      // loadMe on a session that just ended has already switched to login.
      if (e instanceof ApiError && e.kind === 'unauthorized') return;
      this.failure = startFailure(e);
      this.phase = 'failed';
    }
  }

  /** Reads the account and settles on change or ready. */
  async loadMe(): Promise<void> {
    const me = await this.api.get<Me>('me');
    this.me = me;
    this.phase = me.must_change_password ? 'change' : 'ready';
  }

  private async signedIn(res: LoginResponse): Promise<void> {
    this.notice = null;
    if (res.stage === 'totp') {
      this.phase = 'totp';
      return;
    }
    await this.loadMe();
    if (typeof res.recovery_codes_left === 'number') {
      const n = res.recovery_codes_left;
      this.notice =
        n === 0
          ? 'That was your last recovery code. Set up two-factor authentication again to get new ones.'
          : `Recovery code used. ${n} left.`;
    }
  }

  async login(username: string, password: string): Promise<void> {
    await this.signedIn(await this.api.post<LoginResponse>('login', { username, password }));
  }

  async submitTotp(code: string): Promise<void> {
    await this.signedIn(await this.api.post<LoginResponse>('login/totp', { code }));
  }

  async submitRecovery(code: string): Promise<void> {
    await this.signedIn(await this.api.post<LoginResponse>('login/recovery', { code }));
  }

  /** Back from the code step to the password step (drops the half-way session). */
  async cancelSignIn(): Promise<void> {
    await this.logout(null);
  }

  async changePassword(current: string, next: string): Promise<void> {
    await this.api.post('change-password', { current_password: current, new_password: next });
    // From here on the password is changed, whatever happens to the next request.
    this.notice = 'Password changed. Your other sessions were signed out.';
    try {
      await this.loadMe();
    } catch (e) {
      if (e instanceof ApiError && e.kind === 'unauthorized') return; // the login view is showing
      if (this.me) this.me = { ...this.me, must_change_password: false };
      if (this.phase === 'change') this.phase = 'ready';
    }
  }

  /** Ends this session. The page state is dropped even if the request fails. */
  async logout(notice: string | null = SIGNED_OUT): Promise<void> {
    try {
      await this.api.post('logout');
    } catch {
      // Signed out locally either way; the server session then runs out by itself.
    }
    this.api.forget();
    this.me = null;
    this.notice = notice;
    this.phase = 'login';
  }

  /** Ends the user's other sessions; returns how many. */
  async logoutOthers(): Promise<number> {
    return (await this.api.post<{ ended: number }>('sessions/logout-others')).ended;
  }
}

/** The page's one session. Pages use session.api for their requests. */
export const session = new Session();

/** Why the first request failed, in words that tell "no answer" from "refused". */
function startFailure(e: unknown): string {
  if (!(e instanceof ApiError)) return 'The admin area could not be started.';
  switch (e.kind) {
    case 'network':
      return 'The server could not be reached. Check the connection and try again.';
    case 'rate_limited':
      return e.message;
    case 'forbidden':
      return 'The server refused to start a sign-in session (HTTP 403). Open the admin area in a tab of its own, at the address configured for it.';
  }
  return `The server answered with an error (HTTP ${e.status}). Try again later.`;
}

/**
 * The text for a failed change with the server's reference for it, when it
 * gave one: the same id is in the server log and the audit log.
 */
export function errorWithReference(e: unknown): string {
  const text = errorText(e);
  return e instanceof ApiError && e.requestId && !text.includes(e.requestId) ? `${text} Reference: ${e.requestId}` : text;
}

/** The text to show for a failed request. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) return e.message;
  return 'Something went wrong. Try again.';
}
