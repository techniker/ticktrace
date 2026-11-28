import { render } from 'svelte/server';
import { describe, expect, it } from 'vitest';
import { apiFixture } from './apifixture.test-data';
import ReceiverPanel from './ReceiverPanel.svelte';

const NOW = Date.UTC(2026, 10, 24, 12, 0, 0);
const html = (props: Record<string, unknown>) =>
  render(ReceiverPanel, { props: { now: NOW, deviceApi: null, ...props } }).body.replace(/ (class|title)="[^"]*"/g, '');

describe('ReceiverPanel', () => {
  it('lists every constellation with its used satellite numbers', () => {
    const h = html({ deviceApi: apiFixture(NOW) });
    expect(h).toContain('data-testid="receiver-panel"');
    expect(h).toContain('data-testid="rcv-opmode">NORMAL OPERATION<');
    expect(h).toContain('data-testid="rcv-clock">LOCKED<');
    expect(h).toContain('data-testid="rcv-quality">100 ns<');
    expect(h).toContain('21 used of 33 in view');
    const gps = h.slice(h.indexOf('data-testid="rcv-system-gps"'), h.indexOf('data-testid="rcv-system-glonass"'));
    expect(gps).toContain('6 used / 11 in view');
    expect(gps.match(/<li[^>]*>(\d+)<\/li>/g)?.map((x) => x.replace(/<[^>]+>/g, ''))).toEqual(['1', '2', '8', '10', '27', '32']);
    const beidou = h.slice(h.indexOf('data-testid="rcv-system-beidou"'));
    expect(beidou.slice(0, 400)).not.toContain('rcv-ids');
    expect(h).toContain('data-testid="skyplot"');
    expect(h).toContain('data-testid="cn0-bars"');
    expect(h).toContain('data-testid="rcv-antenna">OK<');
    // The API's system data (power, CPU, firmware) is in the device panel's System block.
    expect(h).not.toContain('rcv-psu');
    expect(h).toContain('data-testid="rcv-antenna-supply">4.324 V · 28.52 mA<');
    expect(h).not.toContain('rcv-firmware');
    expect(h).not.toContain('rcv-position');
  });

  it('shows nothing without data or when stale; skips private groups', () => {
    expect(html({ deviceApi: null })).not.toContain('receiver-panel');
    expect(html({ deviceApi: { ...apiFixture(NOW), stale: true } })).not.toContain('receiver-panel');
    const h = html({ deviceApi: apiFixture(NOW, { skyplot: undefined, antenna: undefined }) });
    expect(h).not.toContain('data-testid="skyplot"');
    expect(h).not.toContain('rcv-antenna');
  });

  it('shows gated fields when served', () => {
    const h = html({
      deviceApi: apiFixture(NOW, {
        identifiers: { receiver_firmware: '1.36', receiver_fpga: 'UBX:3.01', antenna_serials: ['ANT-1'] },
        position: { latitude_deg: 50, longitude_deg: 10, altitude_m: 100 },
      }),
    });
    expect(h).toContain('data-testid="rcv-position"');
    expect(h).toContain('50°');
    expect(h).toContain('data-testid="rcv-antenna-serial">ANT-1<');
  });

  it('charts satellites, C/N0 and antenna temperature when series exist', () => {
    const p = (v: number) => ({ t_ns: String(BigInt(NOW - 60_000) * 1_000_000n), v });
    const h = html({
      deviceApi: apiFixture(NOW),
      temp: [{ idx: '', points: [p(1.5)] }],
      sats: [
        { idx: 'gps', points: [p(6)] },
        { idx: 'total', points: [p(21)] },
      ],
    });
    expect(h).toContain('data-testid="rcv-chart-temp"');
    expect(h).toContain('data-testid="rcv-chart-sats"');
    expect(h).not.toContain('rcv-chart-cn0');
  });
});
