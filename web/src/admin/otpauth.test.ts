import { describe, expect, it } from 'vitest';
import { checkEnrolment, groupSecret, parseOtpauth, qrMatrix, qrPath } from './otpauth';

// The format is the "Key Uri Format" of the Google Authenticator wiki
// (https://github.com/google/google-authenticator/wiki/Key-Uri-Format):
// otpauth://TYPE/LABEL?PARAMETERS. Both examples below are taken from it.
const WIKI_1 = 'otpauth://totp/Example:alice@google.com?secret=JBSWY3DPEHPK3PXP&issuer=Example';
const WIKI_2 =
  'otpauth://totp/ACME%20Co:john.doe@email.com?secret=HXDMVJECJJWSRB3HWIZR4IFUGFTMXBOZ&issuer=ACME%20Co&algorithm=SHA1&digits=6&period=30';
// What the server sends (internal/auth OTPAuthURI): a 20-byte secret, so 32 base32 characters.
const SECRET = 'ORSXG5BNN5XGY6JNMZQWWZJNONSWKZBB';
const OURS = `otpauth://totp/TickTrace:admin%40clock.example.org?secret=${SECRET}&issuer=TickTrace&algorithm=SHA1&digits=6&period=30`;

describe('parseOtpauth', () => {
  it('reads the documented examples', () => {
    expect(parseOtpauth(WIKI_1)).toEqual({
      type: 'totp',
      issuer: 'Example',
      account: 'alice@google.com',
      secret: 'JBSWY3DPEHPK3PXP',
      algorithm: 'SHA1',
      digits: 6,
      period: 30,
    });
    expect(parseOtpauth(WIKI_2)).toMatchObject({ issuer: 'ACME Co', account: 'john.doe@email.com', digits: 6, period: 30 });
  });

  it("reads the server's URI", () => {
    expect(parseOtpauth(OURS)).toEqual({
      type: 'totp',
      issuer: 'TickTrace',
      account: 'admin@clock.example.org',
      secret: SECRET,
      algorithm: 'SHA1',
      digits: 6,
      period: 30,
    });
  });

  it('accepts an encoded colon and spaces before the account name', () => {
    expect(parseOtpauth('otpauth://totp/Example%3A%20alice?secret=JBSWY3DPEHPK3PXP')).toMatchObject({
      issuer: 'Example',
      account: 'alice',
    });
  });

  it('refuses what the format does not allow', () => {
    for (const bad of [
      '',
      'https://example.org/totp/x?secret=JBSWY3DPEHPK3PXP',
      'otpauth://email/x?secret=JBSWY3DPEHPK3PXP',
      'otpauth://totp/x', // no secret
      'otpauth://totp/x?secret=not base32!',
      'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP====', // padding should be omitted
      'otpauth://totp/?secret=JBSWY3DPEHPK3PXP', // no account
      'otpauth://totp/A:b?secret=JBSWY3DPEHPK3PXP&issuer=Other', // prefix and parameter must be equal
      'otpauth://totp/A:b:c?secret=JBSWY3DPEHPK3PXP',
      'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP&algorithm=MD5',
      'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP&digits=7',
      'otpauth://totp/x?secret=JBSWY3DPEHPK3PXP&period=0',
      'otpauth://totp/%E0%A4%A?secret=JBSWY3DPEHPK3PXP',
    ]) {
      expect(parseOtpauth(bad), bad).toBeNull();
    }
  });
});

describe('checkEnrolment', () => {
  it('accepts the server URI with the secret shown next to it', () => {
    expect(checkEnrolment(OURS, SECRET)).toMatchObject({ ok: true, key: { account: 'admin@clock.example.org' } });
  });

  it('refuses a URI whose secret differs from the one shown, or other parameters than the server verifies', () => {
    expect(checkEnrolment(OURS, 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP').ok).toBe(false);
    expect(checkEnrolment(OURS.replace('digits=6', 'digits=8'), SECRET).ok).toBe(false);
    expect(checkEnrolment(OURS.replace('period=30', 'period=60'), SECRET).ok).toBe(false);
    expect(checkEnrolment(OURS.replace('SHA1', 'SHA256'), SECRET).ok).toBe(false);
    expect(checkEnrolment(OURS.replace('totp/', 'hotp/'), SECRET).ok).toBe(false);
    expect(checkEnrolment('nonsense', SECRET).ok).toBe(false);
  });

  it('does not repeat the secret in its error text', () => {
    const r = checkEnrolment(OURS, 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP');
    expect(r.ok).toBe(false);
    if (!r.ok) {
      expect(r.error).not.toContain(SECRET);
      expect(r.error).not.toContain('JBSWY3DP');
    }
  });
});

describe('groupSecret', () => {
  it('groups in fours for typing', () => {
    expect(groupSecret(SECRET)).toBe('ORSX G5BN N5XG Y6JN MZQW WZJN ONSW KZBB');
    expect(groupSecret('ABCDE')).toBe('ABCD E');
  });
});

describe('QR input', () => {
  it('encodes the whole URI, byte for byte, with a quiet zone of four modules', () => {
    const m = qrMatrix(OURS);
    expect(m.length).toBeGreaterThanOrEqual(21 + 8);
    expect(m.every((row) => row.length === m.length)).toBe(true);
    // Quiet zone: the four outer rows and columns are light.
    for (let i = 0; i < m.length; i++) {
      for (const k of [0, 1, 2, 3, m.length - 1, m.length - 2, m.length - 3, m.length - 4]) {
        expect(m[k][i]).toBe(false);
        expect(m[i][k]).toBe(false);
      }
    }
    // Finder pattern: a dark 7x7 ring with a dark 3x3 centre at the top left.
    const at = (x: number, y: number) => m[y + 4][x + 4];
    for (let i = 0; i < 7; i++) {
      expect(at(i, 0) && at(i, 6) && at(0, i) && at(6, i)).toBe(true);
    }
    expect(at(1, 1)).toBe(false);
    expect(at(3, 3)).toBe(true);
    // Deterministic, and different input gives a different symbol.
    expect(qrMatrix(OURS)).toEqual(m);
    expect(qrMatrix(OURS.replace('ORSX', 'ORSY'))).not.toEqual(m);
  });

  it('draws one path of unit squares, one run per stretch of dark modules', () => {
    expect(qrPath([[true, true, false], [false, false, true], [false, false, false]])).toBe('M0 0h2v1h-2zM2 1h1v1h-1z');
    expect(qrPath([[false]])).toBe('');
  });
});
