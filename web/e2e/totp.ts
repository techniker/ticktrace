// A small authenticator for the tests: RFC 6238 TOTP (HMAC-SHA-1, 30 s,
// 6 digits) over RFC 4226 HOTP, as the server verifies it.
import { createHmac } from 'node:crypto';

const ALPHABET = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';

export function base32Decode(s: string): Buffer {
  let bits = 0;
  let acc = 0;
  const out: number[] = [];
  for (const ch of s.replace(/[\s=]/g, '').toUpperCase()) {
    const v = ALPHABET.indexOf(ch);
    if (v < 0) throw new Error('not base32');
    acc = (acc << 5) | v;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      out.push((acc >> bits) & 0xff);
    }
  }
  return Buffer.from(out);
}

export function base32Encode(b: Buffer): string {
  let bits = 0;
  let acc = 0;
  let out = '';
  for (const byte of b) {
    acc = (acc << 8) | byte;
    bits += 8;
    while (bits >= 5) {
      bits -= 5;
      out += ALPHABET[(acc >> bits) & 31];
    }
  }
  if (bits > 0) out += ALPHABET[(acc << (5 - bits)) & 31];
  return out;
}

/** RFC 4226 HOTP. */
export function hotp(key: Buffer, counter: number, digits = 6): string {
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(counter));
  const mac = createHmac('sha1', key).update(msg).digest();
  const off = mac[mac.length - 1] & 0x0f;
  const bin = ((mac[off] & 0x7f) << 24) | (mac[off + 1] << 16) | (mac[off + 2] << 8) | mac[off + 3];
  return String(bin % 10 ** digits).padStart(digits, '0');
}

export const PERIOD_S = 30;
export const stepAt = (ms: number) => Math.floor(ms / 1000 / PERIOD_S);

/**
 * Produces codes the server will accept one after the other. The server
 * takes the current step and the one before, and never a step at or before
 * the last one it accepted. So each code comes from the earliest acceptable
 * step after the previous code's; when there is none yet, next() waits for
 * the step to turn.
 */
export class Authenticator {
  private last = -1;
  private readonly key: Buffer;

  constructor(secretBase32: string) {
    this.key = base32Decode(secretBase32);
  }

  async next(): Promise<string> {
    for (;;) {
      const now = stepAt(Date.now());
      const step = Math.max(now - 1, this.last + 1);
      if (step <= now) {
        // Not in the last seconds of the step: the code must still be
        // acceptable when the request arrives. That holds for a code of the
        // step before as well: the server takes it only until the current
        // step ends, so it gets the same margin.
        const leftMs = (now + 1) * PERIOD_S * 1000 - Date.now();
        if (leftMs > 3000) {
          this.last = step;
          return hotp(this.key, step);
        }
      }
      await new Promise((r) => setTimeout(r, 250));
    }
  }
}
