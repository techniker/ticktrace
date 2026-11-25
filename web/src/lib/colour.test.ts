import { describe, expect, it } from 'vitest';
import { ciede2000, contrastRatio, hexToLab, minPairwise, simulateHex, simulateLinear, type Lab } from './colour.ts';

// Sharma, Wu & Dalal (2005), supplementary test data (all 34 pairs):
// L1 a1 b1 L2 a2 b2 ΔE00.
const SHARMA: number[][] = [
  [50.0, 2.6772, -79.7751, 50.0, 0.0, -82.7485, 2.0425],
  [50.0, 3.1571, -77.2803, 50.0, 0.0, -82.7485, 2.8615],
  [50.0, 2.8361, -74.02, 50.0, 0.0, -82.7485, 3.4412],
  [50.0, -1.3802, -84.2814, 50.0, 0.0, -82.7485, 1.0],
  [50.0, -1.1848, -84.8006, 50.0, 0.0, -82.7485, 1.0],
  [50.0, -0.9009, -85.5211, 50.0, 0.0, -82.7485, 1.0],
  [50.0, 0.0, 0.0, 50.0, -1.0, 2.0, 2.3669],
  [50.0, -1.0, 2.0, 50.0, 0.0, 0.0, 2.3669],
  [50.0, 2.49, -0.001, 50.0, -2.49, 0.0009, 7.1792],
  [50.0, 2.49, -0.001, 50.0, -2.49, 0.001, 7.1792],
  [50.0, 2.49, -0.001, 50.0, -2.49, 0.0011, 7.2195],
  [50.0, 2.49, -0.001, 50.0, -2.49, 0.0012, 7.2195],
  [50.0, -0.001, 2.49, 50.0, 0.0009, -2.49, 4.8045],
  [50.0, -0.001, 2.49, 50.0, 0.001, -2.49, 4.8045],
  [50.0, -0.001, 2.49, 50.0, 0.0011, -2.49, 4.7461],
  [50.0, 2.5, 0.0, 50.0, 0.0, -2.5, 4.3065],
  [50.0, 2.5, 0.0, 73.0, 25.0, -18.0, 27.1492],
  [50.0, 2.5, 0.0, 61.0, -5.0, 29.0, 22.8977],
  [50.0, 2.5, 0.0, 56.0, -27.0, -3.0, 31.903],
  [50.0, 2.5, 0.0, 58.0, 24.0, 15.0, 19.4535],
  [50.0, 2.5, 0.0, 50.0, 3.1736, 0.5854, 1.0],
  [50.0, 2.5, 0.0, 50.0, 3.2972, 0.0, 1.0],
  [50.0, 2.5, 0.0, 50.0, 1.8634, 0.5757, 1.0],
  [50.0, 2.5, 0.0, 50.0, 3.2592, 0.335, 1.0],
  [60.2574, -34.0099, 36.2677, 60.4626, -34.1751, 39.4387, 1.2644],
  [63.0109, -31.0961, -5.8663, 62.8187, -29.7946, -4.0864, 1.263],
  [61.2901, 3.7196, -5.3901, 61.4292, 2.248, -4.962, 1.8731],
  [35.0831, -44.1164, 3.7933, 35.0232, -40.0716, 1.5901, 1.8645],
  [22.7233, 20.0904, -46.694, 23.0331, 14.973, -42.5619, 2.0373],
  [36.4612, 47.858, 18.3852, 36.2715, 50.5065, 21.2231, 1.4146],
  [90.8027, -2.0831, 1.441, 91.1528, -1.6435, 0.0447, 1.4441],
  [90.9257, -0.5406, -0.9208, 88.6381, -0.8985, -0.7239, 1.5381],
  [6.7747, -0.2908, -2.4247, 5.8714, -0.0985, -2.2286, 0.6377],
  [2.0776, 0.0795, -1.135, 0.9033, -0.0636, -0.5514, 0.9082],
];

describe('ciede2000', () => {
  it('matches all 34 Sharma (2005) reference pairs to 4 decimals', () => {
    for (const [L1, a1, b1, L2, a2, b2, de] of SHARMA) {
      expect(ciede2000([L1, a1, b1], [L2, a2, b2])).toBeCloseTo(de, 4);
    }
  });

  it('is symmetric and zero for identical colours', () => {
    const x: Lab = [40, 20, -30];
    const y: Lab = [55, -10, 12];
    expect(ciede2000(x, y)).toBeCloseTo(ciede2000(y, x), 10);
    expect(ciede2000(x, x)).toBe(0);
  });
});

describe('contrastRatio (WCAG 2.2)', () => {
  it('black on white is 21:1, a colour on itself 1:1', () => {
    expect(contrastRatio('#000000', '#ffffff')).toBeCloseTo(21, 10);
    expect(contrastRatio('#0072B2', '#0072B2')).toBe(1);
  });

  it('matches the well-known AA boundary greys and published values', () => {
    // #767676 is the lightest grey that passes 4.5:1 on white; #777777 fails.
    expect(contrastRatio('#767676', '#ffffff')).toBeCloseTo(4.54, 2);
    expect(contrastRatio('#777777', '#ffffff')).toBeCloseTo(4.48, 2);
    // Okabe–Ito blue and vermillion on white.
    expect(contrastRatio('#0072B2', '#ffffff')).toBeCloseTo(5.19, 2);
    expect(contrastRatio('#D55E00', '#ffffff')).toBeCloseTo(3.87, 2);
  });

  it('is symmetric', () => {
    expect(contrastRatio('#151820', '#E69F00')).toBe(contrastRatio('#E69F00', '#151820'));
  });
});

describe('CIELAB', () => {
  it('white is L 100, a = b = 0; black is L 0', () => {
    const w = hexToLab('#ffffff');
    expect(w[0]).toBeCloseTo(100, 2);
    expect(w[1]).toBeCloseTo(0, 2);
    expect(w[2]).toBeCloseTo(0, 2);
    expect(hexToLab('#000000')[0]).toBeCloseTo(0, 6);
  });

  it('sRGB red is about L 53.24, a 80.09, b 67.20 (D65)', () => {
    const [L, a, b] = hexToLab('#ff0000');
    expect(L).toBeCloseTo(53.24, 1);
    expect(a).toBeCloseTo(80.09, 1);
    expect(b).toBeCloseTo(67.2, 1);
  });
});

describe('CVD simulation (Machado 2009, severity 1)', () => {
  it('leaves neutral greys unchanged (each matrix row sums to 1)', () => {
    for (const v of ['protanopia', 'deuteranopia', 'tritanopia'] as const) {
      expect(simulateHex('#808080', v)).toBe('#808080');
      expect(simulateHex('#ffffff', v)).toBe('#ffffff');
    }
  });

  it('collapses a red/green pair for protanopes and deuteranopes but not for normal vision', () => {
    const pair = ['#d4442a', '#6f8c00'];
    expect(minPairwise(pair, 'normal').de).toBeGreaterThan(30);
    expect(minPairwise(pair, 'deuteranopia').de).toBeLessThan(10);
  });

  it('applies the matrix in linear RGB (mid-value colour, computed by hand)', () => {
    // #cc6633 → encoded 0.8, 0.4, 0.2 → linear ((c + 0.055) / 1.055)^2.4:
    //   r = 0.603827, g = 0.132868, b = 0.033105.
    // Protanopia row 1: 0.152286·r + 1.052583·g − 0.204868·b = 0.225027
    //            row 2: 0.114503·r + 0.786281·g + 0.099216·b = 0.176896
    //            row 3: −0.003882·r − 0.048116·g + 1.051998·b = 0.026089
    // (Applied to the encoded values instead, row 1 would give 0.502.)
    const [r, g, b] = simulateLinear('#cc6633', 'protanopia');
    expect(r).toBeCloseTo(0.225027, 5);
    expect(g).toBeCloseTo(0.176896, 5);
    expect(b).toBeCloseTo(0.026089, 5);
  });

  it('applies the matrix column for a pure primary', () => {
    // Pure linear red through the protanopia matrix: first column.
    const [r, g, b] = simulateLinear('#ff0000', 'protanopia');
    expect(r).toBeCloseTo(0.152286, 6);
    expect(g).toBeCloseTo(0.114503, 6);
    expect(b).toBeCloseTo(0, 6); // -0.003882 clamped to the gamut
  });
});
