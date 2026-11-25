import { expect, test, type Page } from '@playwright/test';
import { config } from './helpers';

// The kiosk beep flow with a fake AudioContext: ?beep=1 shows a tap-to-enable
// control, the tap creates the context, and the beeps land on the server's
// :55–:59 seconds (short) and :00 (long). The fake context's clock is
// performance.now() in seconds, so a scheduled start maps straight back to
// the performance.now() at which it is heard.

const BEEP = { short_hz: 880, short_ms: 100, long_hz: 1760, long_ms: 500 };
const LATENCY_S = 0.02;

interface Start {
  hz: number;
  start: number;
  stop: number | null;
}

/** Installs the fake before any page script runs; mode picks the latency source. */
async function fakeAudio(page: Page, mode: 'outputLatency' | 'timestamp') {
  await page.addInitScript(
    ({ mode, latency }) => {
      const starts: { hz: number; start: number; stop: number | null }[] = [];
      (window as unknown as { __beeps: typeof starts }).__beeps = starts;
      const param = () => ({
        value: 0,
        setValueAtTime() {},
        linearRampToValueAtTime() {},
        cancelScheduledValues() {},
      });
      class FakeContext {
        state = 'running';
        destination = {};
        baseLatency = 0.005;
        outputLatency = mode === 'outputLatency' ? latency : 0;
        get currentTime() {
          return performance.now() / 1000;
        }
        getOutputTimestamp() {
          if (mode !== 'timestamp') return { contextTime: 0, performanceTime: 0 };
          // The sample rendered `latency` ago in context time leaves the device now.
          const p = performance.now();
          return { contextTime: p / 1000 - latency, performanceTime: p };
        }
        createOscillator() {
          const rec = { hz: 0, start: NaN, stop: null as number | null };
          return {
            type: 'sine',
            frequency: {
              set value(v: number) {
                rec.hz = v;
              },
              get value() {
                return rec.hz;
              },
            },
            onended: null,
            connect() {},
            disconnect() {},
            start(when: number) {
              rec.start = when;
              starts.push(rec);
            },
            stop(when?: number) {
              if (rec.stop === null) rec.stop = when ?? null;
            },
          };
        }
        createGain() {
          return { gain: param(), connect() {}, disconnect() {} };
        }
        resume() {
          return Promise.resolve();
        }
        close() {
          this.state = 'closed';
          return Promise.resolve();
        }
        addEventListener() {}
        removeEventListener() {}
      }
      (window as unknown as { AudioContext: unknown }).AudioContext = FakeContext;
    },
    { mode, latency: LATENCY_S },
  );
}

// The page's clock in this test is Playwright's (page.clock): Date,
// performance.now(), timers and animation frames all follow it, and so do
// the fake audio context (its clock is performance.now()) and the fake time
// server below. Nothing depends on how fast the machine is: once the beep is
// on, the clock is paused and then run through the end of the minute in the
// test's own steps.
const START = new Date('2026-03-01T12:00:30Z');

/**
 * A time server inside the page: a WebSocket whose answers carry the page
 * clock's own time, so the page's "server time" is exactly its Date. Each
 * reply comes 2 ms after the request and is stamped with the middle of that
 * round trip, as a symmetric network would give.
 */
async function pageClockTimeServer(page: Page) {
  await page.addInitScript(() => {
    class FakeSocket {
      readyState = 0;
      onopen: (() => void) | null = null;
      onmessage: ((ev: { data: string }) => void) | null = null;
      onclose: (() => void) | null = null;
      onerror: (() => void) | null = null;
      constructor() {
        setTimeout(() => {
          this.readyState = 1;
          this.onopen?.();
        }, 1);
      }
      send(data: string) {
        const { i } = JSON.parse(data) as { i: number };
        setTimeout(() => {
          if (this.readyState !== 1) return;
          const ns = (BigInt(Date.now() - 1) * 1_000_000n).toString();
          this.onmessage?.({ data: JSON.stringify({ i, t2: ns, t3: ns }) });
        }, 2);
      }
      close() {
        if (this.readyState === 3) return;
        this.readyState = 3;
        setTimeout(() => this.onclose?.(), 0);
      }
    }
    (window as unknown as { WebSocket: unknown }).WebSocket = FakeSocket;
  });
}

for (const mode of ['outputLatency', 'timestamp'] as const) {
  test(`tap to enable, then the minute beeps on the server's seconds (${mode})`, async ({ page }) => {
    await page.clock.install({ time: START });
    await fakeAudio(page, mode);
    await pageClockTimeServer(page);
    await config(page, { beep: BEEP });
    await page.goto('/clock/digital?beep=1');
    await expect(page.getByTestId('kiosk')).toHaveAttribute('data-state', 'synced', { timeout: 10_000 });

    const b = page.getByTestId('beep-toggle');
    await expect(b).toHaveText('Tap to enable beep');
    await b.click();
    await expect(b).toHaveText('Beep on');
    const label = mode === 'timestamp' ? 'output timestamp' : 'outputLatency';
    await expect(page.getByTestId('beep-latency')).toHaveText(`audio latency compensated (${label})`);

    // Until here the page clock ran along with real time from :30. Stop it at
    // :54.2 (no beep is due before :55 minus the lookahead) and run it to
    // :01 in steps of the page's own timers.
    const second = (await page.evaluate(() => Date.now())) % 60_000;
    expect(second, 'loading, synchronising and enabling took the page past :54').toBeLessThan(54_000);
    await page.clock.pauseAt(new Date(START.getTime() - 30_000 + 54_200));
    expect(await page.evaluate(() => (window as unknown as { __beeps: Start[] }).__beeps.length)).toBe(0);
    await page.clock.runFor(6_800);

    const { beeps, perf, date } = await page.evaluate(() => ({
      beeps: (window as unknown as { __beeps: Start[] }).__beeps.slice(),
      perf: performance.now(),
      date: Date.now(),
    }));
    expect(date % 60_000).toBe(1_000);

    // Five short beeps followed by the long one, and nothing else.
    expect(beeps.map((s) => s.hz)).toEqual([...Array(5).fill(BEEP.short_hz), BEEP.long_hz]);
    // One second apart on the context timeline, with the configured lengths.
    for (let k = 1; k <= 5; k++) expect(Math.abs(beeps[k].start - beeps[k - 1].start - 1)).toBeLessThan(0.002);
    expect(beeps[0].stop! - beeps[0].start).toBeCloseTo(BEEP.short_ms / 1000, 6);
    expect(beeps[5].stop! - beeps[5].start).toBeCloseTo(BEEP.long_ms / 1000, 6);

    // Each beep is heard on its second of server time: its start plus the
    // output latency is the performance.now() at which it leaves the device,
    // and server time is the page's Date here.
    const heard = (k: number) => date + (beeps[k].start * 1000 + LATENCY_S * 1000 - perf);
    for (let k = 0; k <= 5; k++) {
      const off = ((((heard(k) + 500) % 1000) + 1000) % 1000) - 500;
      expect(Math.abs(off), `beep ${k} is ${off.toFixed(2)} ms from its second`).toBeLessThan(3);
    }
    expect(Math.round(heard(5) / 1000) % 60).toBe(0);
    expect(Math.round(heard(0) / 1000) % 60).toBe(55);
  });
}
