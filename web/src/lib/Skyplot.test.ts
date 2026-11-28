import { render } from 'svelte/server';
import { describe, expect, it } from 'vitest';
import type { SkySat } from './api';
import Cn0Bars from './Cn0Bars.svelte';
import Skyplot from './Skyplot.svelte';

const sats: SkySat[] = [
  { system: 'GPS', sv: 2, azimuth_deg: 0, elevation_deg: 90, cn0_dbhz: 50, locked: true },
  { system: 'GPS', sv: 8, azimuth_deg: 90, elevation_deg: 0, cn0_dbhz: 25, locked: true },
  { system: 'GLONASS', sv: 5, azimuth_deg: 180, elevation_deg: 45, cn0_dbhz: 30, locked: false },
];

describe('Skyplot', () => {
  it('draws one labelled dot per satellite, north up and east right, zenith centred', () => {
    const h = render(Skyplot, { props: { satellites: sats } }).body;
    expect(h.match(/data-testid="sky-sat"/g)).toHaveLength(3);
    // Zenith at the centre (120, 120), east on the horizon at (220, 120).
    expect(h).toMatch(/data-sat="G02"[^]*?cx="120" cy="120"/);
    expect(h).toMatch(/data-sat="G08"[^]*?cx="220" cy="120"/);
    // Colours: green at 50 dB-Hz, red at 25; unlocked is hollow grey.
    expect(h).toContain('fill="#1a9850"');
    expect(h).toContain('fill="#d73027"');
    expect(h).toMatch(/data-locked="false"[^]*?fill="none" stroke="#9ca3af"/);
    expect(h).toContain('>N<');
    expect(h).toContain('>E<');
    expect(h).toContain('3 satellites, 2 locked');
    expect(h).not.toMatch(/<[^>]+ style="/); // no inline style attributes in the SVG markup
  });

  it('bars per constellation', () => {
    const h = render(Cn0Bars, { props: { satellites: sats } }).body;
    expect(h).toContain('data-testid="cn0-gps"');
    expect(h).toContain('data-testid="cn0-glonass"');
    expect(h.match(/data-testid="cn0-bar"/g)).toHaveLength(3);
  });
});
