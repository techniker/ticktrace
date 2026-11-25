// Form helpers for the admin login and account views. The server is the
// authority on passwords (internal/auth CheckPassword: length, a list of
// common passwords, words from the context); the page only hints at the
// length and checks what only it can know (the repeated entry).

/** The server's minimum, in characters (code points after NFC). */
export const MIN_PASSWORD_LENGTH = 15;

/** Characters as the server counts them. */
export function passwordLength(pw: string): number {
  return [...pw.normalize('NFC')].length;
}

/** The length hint under a new-password field. No composition rules. */
export function passwordLengthHint(pw: string): { ok: boolean; text: string } {
  const n = passwordLength(pw);
  if (n === 0) return { ok: false, text: `At least ${MIN_PASSWORD_LENGTH} characters.` };
  if (n < MIN_PASSWORD_LENGTH) return { ok: false, text: `${n} of at least ${MIN_PASSWORD_LENGTH} characters.` };
  return { ok: true, text: `${n} characters.` };
}

/** What keeps a new password from being sent at all; null when nothing does. */
export function newPasswordProblem(pw: string, repeat: string): string | null {
  if (pw === '') return 'Enter a new password.';
  if (pw !== repeat) return 'The two new passwords differ.';
  return null;
}

/**
 * True when the page was opened over plain HTTP on another machine: the
 * session cookie is Secure, so the browser will drop it and signing in
 * cannot work.
 */
export function needsHttps(protocol: string, hostname: string): boolean {
  if (protocol === 'https:') return false;
  return !['localhost', '127.0.0.1', '[::1]'].includes(hostname);
}

/** An authenticator code as typed, without spaces. */
export function cleanTotpCode(s: string): string {
  return s.replace(/\s+/g, '');
}

export function isTotpCode(s: string): boolean {
  return /^[0-9]{6}$/.test(s);
}

/** A recovery code as typed; the server ignores case, hyphens and spaces. */
export function cleanRecoveryCode(s: string): string {
  return s.trim();
}
