import { describe, expect, it } from 'vitest';
import {
  MIN_PASSWORD_LENGTH,
  cleanRecoveryCode,
  cleanTotpCode,
  isTotpCode,
  needsHttps,
  newPasswordProblem,
  passwordLength,
  passwordLengthHint,
} from './forms';

describe('password length hint', () => {
  it('counts characters (code points after NFC), like the server', () => {
    expect(MIN_PASSWORD_LENGTH).toBe(15);
    expect(passwordLength('')).toBe(0);
    expect(passwordLength('abc')).toBe(3);
    expect(passwordLength('🙂🙂')).toBe(2);
    expect(passwordLength('é')).toBe(1); // e + combining acute composes to é
  });

  it('says how many are missing, and nothing about composition', () => {
    expect(passwordLengthHint('')).toEqual({ ok: false, text: 'At least 15 characters.' });
    expect(passwordLengthHint('abcdefghij')).toEqual({ ok: false, text: '10 of at least 15 characters.' });
    expect(passwordLengthHint('abcdefghijklmno')).toEqual({ ok: true, text: '15 characters.' });
    // All lower case, no digit, no symbol: long enough is all the hint asks.
    expect(passwordLengthHint('correct horse battery staple').ok).toBe(true);
  });
});

describe('newPasswordProblem', () => {
  it('only checks what the browser can know: filled in and repeated correctly', () => {
    expect(newPasswordProblem('', '')).toBe('Enter a new password.');
    expect(newPasswordProblem('abc', 'abd')).toBe('The two new passwords differ.');
    // A short password is not refused here: the server decides and explains.
    expect(newPasswordProblem('short', 'short')).toBeNull();
    expect(newPasswordProblem('a long enough passphrase', 'a long enough passphrase')).toBeNull();
  });
});

describe('needsHttps', () => {
  it('is true over plain HTTP anywhere but on this machine', () => {
    expect(needsHttps('http:', 'clock.example.org')).toBe(true);
    expect(needsHttps('http:', '192.168.1.20')).toBe(true);
    expect(needsHttps('http:', 'localhost')).toBe(false);
    expect(needsHttps('http:', '127.0.0.1')).toBe(false);
    expect(needsHttps('http:', '[::1]')).toBe(false);
    expect(needsHttps('https:', 'clock.example.org')).toBe(false);
  });
});

describe('codes', () => {
  it('strips spaces from an authenticator code', () => {
    expect(cleanTotpCode(' 123 456 ')).toBe('123456');
    expect(isTotpCode('123456')).toBe(true);
    expect(isTotpCode('12345')).toBe(false);
    expect(isTotpCode('12345a')).toBe(false);
    expect(isTotpCode('1234567')).toBe(false);
  });

  it('trims a recovery code and leaves its form to the server', () => {
    expect(cleanRecoveryCode('  abcd-efgh-ijkl \n')).toBe('abcd-efgh-ijkl');
  });
});
