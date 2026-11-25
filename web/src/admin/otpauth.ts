// The authenticator enrolment URI and its QR code.
//
// Format: "Key Uri Format" of the Google Authenticator wiki
// (https://github.com/google/google-authenticator/wiki/Key-Uri-Format):
//
//   otpauth://TYPE/LABEL?PARAMETERS
//   label = accountname / issuer (":" / "%3A") *"%20" accountname
//
// secret is required, Base32 without padding; issuer is recommended and, when
// the label has an issuer prefix too, the two should be equal; neither may
// contain a colon; algorithm (SHA1 default, SHA256, SHA512), digits (6
// default, or 8) and period (30 default) are optional.
//
// The server builds the URI (internal/auth OTPAuthURI). Before it is drawn as
// a QR code it is parsed here and compared with the secret shown for typing,
// so the two ways of enrolling cannot disagree.

import { encode } from 'uqr';

export interface OtpKey {
  type: 'totp' | 'hotp';
  issuer: string;
  account: string;
  secret: string;
  algorithm: 'SHA1' | 'SHA256' | 'SHA512';
  digits: 6 | 8;
  period: number;
}

const PREFIX = 'otpauth://';
const BASE32 = /^[A-Z2-7]+$/;

function decode(s: string): string | null {
  try {
    return decodeURIComponent(s);
  } catch {
    return null;
  }
}

/** Parses an otpauth URI; null when it does not follow the format. */
export function parseOtpauth(uri: string): OtpKey | null {
  if (!uri.startsWith(PREFIX)) return null;
  const rest = uri.slice(PREFIX.length);
  const q = rest.indexOf('?');
  if (q < 0) return null;
  const slash = rest.indexOf('/');
  if (slash < 0 || slash > q) return null;
  const type = rest.slice(0, slash);
  if (type !== 'totp' && type !== 'hotp') return null;

  const label = decode(rest.slice(slash + 1, q));
  if (label === null) return null;
  const parts = label.split(':');
  if (parts.length > 2) return null;
  const account = (parts.length === 2 ? parts[1] : parts[0]).replace(/^ +/, '');
  const prefix = parts.length === 2 ? parts[0] : null;
  if (account === '' || prefix === '') return null;

  let params: URLSearchParams;
  try {
    // Percent-decoding only: a literal "+" is not a space in this format.
    params = new URLSearchParams(rest.slice(q + 1).replace(/\+/g, '%2B'));
  } catch {
    return null;
  }
  const secret = params.get('secret');
  if (!secret || !BASE32.test(secret)) return null;

  const issuerParam = params.get('issuer');
  if (issuerParam !== null && (issuerParam === '' || issuerParam.includes(':'))) return null;
  if (prefix !== null && issuerParam !== null && prefix !== issuerParam) return null;
  const issuer = issuerParam ?? prefix ?? '';

  const algorithm = params.get('algorithm') ?? 'SHA1';
  if (algorithm !== 'SHA1' && algorithm !== 'SHA256' && algorithm !== 'SHA512') return null;
  const digits = Number(params.get('digits') ?? '6');
  if (digits !== 6 && digits !== 8) return null;
  const period = Number(params.get('period') ?? '30');
  if (!Number.isInteger(period) || period <= 0) return null;

  return { type, issuer, account, secret, algorithm, digits, period };
}

export type Enrolment = { ok: true; key: OtpKey } | { ok: false; error: string };

/**
 * Checks the URI the server sent against the secret shown next to it and
 * against what the server verifies (RFC 6238 with HMAC-SHA-1, 6 digits,
 * 30 s). The error never repeats the secret.
 */
export function checkEnrolment(uri: string, secret: string): Enrolment {
  const key = parseOtpauth(uri);
  if (!key) return { ok: false, error: 'The server sent an enrolment address this page cannot read.' };
  if (key.type !== 'totp' || key.algorithm !== 'SHA1' || key.digits !== 6 || key.period !== 30) {
    return { ok: false, error: 'The enrolment address asks for a kind of code this server does not use.' };
  }
  if (key.secret !== secret) {
    return { ok: false, error: 'The enrolment address and the key shown do not match.' };
  }
  return { ok: true, key };
}

/** The Base32 secret in groups of four, for typing into an authenticator. */
export function groupSecret(secret: string): string {
  return secret.replace(/(.{4})(?=.)/g, '$1 ');
}

/** Quiet zone in modules; ISO/IEC 18004 asks for four. */
export const QR_QUIET_ZONE = 4;

/**
 * The QR symbol of text as rows of modules (true = dark), quiet zone
 * included. Error correction level M: the code is read off a screen, where
 * damage is not the problem and a smaller symbol scans more easily.
 */
export function qrMatrix(text: string): boolean[][] {
  return encode(text, { ecc: 'M', border: QR_QUIET_ZONE }).data;
}

/** One SVG path (unit squares, one rectangle per run of dark modules). */
export function qrPath(matrix: readonly (readonly boolean[])[]): string {
  let d = '';
  for (let y = 0; y < matrix.length; y++) {
    const row = matrix[y];
    for (let x = 0; x < row.length; x++) {
      if (!row[x]) continue;
      let w = 1;
      while (x + w < row.length && row[x + w]) w++;
      d += `M${x} ${y}h${w}v1h-${w}z`;
      x += w;
    }
  }
  return d;
}
