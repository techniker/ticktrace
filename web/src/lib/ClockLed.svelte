<script lang="ts">
  // LED dot-matrix face on canvas: HH:MM:SS (HH:MM with seconds off) in
  // 5×7-dot digits, a ring of 60
  // dots lit progressively through the minute with marker dots at the
  // quarter positions, and day number, weekday and month in dot text below.
  // Drawn in a 400 × 400 logical space. The canvas is redrawn only when the
  // shown second (or size, colour, state) changes, from precomputed dot
  // positions, so the per-frame work is one key comparison.
  import { onMount } from 'svelte';
  import type { LedColor } from './dashboard';
  import type { Frame } from './clockframe';
  import { COLON, GLYPHS, GLYPH_COLS, GLYPH_ROWS } from './ledfont';
  import { utcParts, zoneInfo, zoneLabel, zonedParts } from './time';

  let { frame, tz, color = 'red', seconds = true }: { frame: Frame; tz: string; color?: LedColor; seconds?: boolean } =
    $props();

  const RGB: Record<LedColor, [number, number, number]> = {
    red: [255, 59, 47],
    amber: [255, 176, 0],
    green: [57, 226, 106],
  };
  const C = 200;
  const RING_R = 176;
  const MARK_R = 190;
  const RING_DOT = 4.2;
  const ring = new Float32Array(120);
  for (let i = 0; i < 60; i++) {
    const a = (i * Math.PI) / 30;
    ring[2 * i] = C + RING_R * Math.sin(a);
    ring[2 * i + 1] = C - RING_R * Math.cos(a);
  }
  const marks = new Float32Array(8);
  for (let q = 0; q < 4; q++) {
    const a = (q * Math.PI) / 2;
    marks[2 * q] = C + MARK_R * Math.sin(a);
    marks[2 * q + 1] = C - MARK_R * Math.cos(a);
  }
  const WD = ['MON', 'TUE', 'WED', 'THU', 'FRI', 'SAT', 'SUN'];
  const MON = ['JAN', 'FEB', 'MAR', 'APR', 'MAY', 'JUN', 'JUL', 'AUG', 'SEP', 'OCT', 'NOV', 'DEC'];

  let canvas: HTMLCanvasElement | undefined = $state();
  let ctx: CanvasRenderingContext2D | null = null;
  let size = 0;
  const scratch = utcParts(0);

  function dot(c: CanvasRenderingContext2D, x: number, y: number, r: number) {
    c.moveTo(x + r, y);
    c.arc(x, y, r, 0, 2 * Math.PI);
  }

  // One pass per path: unlit dots first, then lit (lit === true) dots.
  function glyph(c: CanvasRenderingContext2D, g: Uint8Array, cols: number, x0: number, y0: number, pitch: number, r: number, lit: boolean) {
    for (let row = 0; row < GLYPH_ROWS; row++) {
      for (let col = 0; col < cols; col++) {
        const on = ((g[row] >> (cols - 1 - col)) & 1) === 1;
        if (on === lit) dot(c, x0 + col * pitch, y0 + row * pitch, r);
      }
    }
  }

  function text(c: CanvasRenderingContext2D, s: string, cy: number, pitch: number, r: number, lit: boolean) {
    const cols = s.length * (GLYPH_COLS + 1) - 1;
    const x0 = C - ((cols - 1) * pitch) / 2;
    for (let i = 0; i < s.length; i++) {
      if (s[i] === ' ') continue; // no dot cell between words
      const g = GLYPHS.get(s[i]) ?? GLYPHS.get(' ')!;
      glyph(c, g, GLYPH_COLS, x0 + i * (GLYPH_COLS + 1) * pitch, cy, pitch, r, lit);
    }
  }

  // HH:MM (25 columns) or HH:MM:SS (37 columns). Six digits fit inside the
  // ring only at a smaller pitch, so the row is placed lower, where the ring
  // is wider; HH:MM keeps the large digits.
  function clockRow(c: CanvasRenderingContext2D, digits: string, lit: boolean) {
    const withSeconds = digits.length === 6;
    const pitch = withSeconds ? 8 : 11.5;
    const r = withSeconds ? 3.1 : 4.4;
    const y0 = withSeconds ? 132 : 104;
    const cells: [Uint8Array, number][] = [];
    for (let i = 0; i < digits.length; i++) {
      if (i > 0 && i % 2 === 0) cells.push([COLON, 1]);
      cells.push([GLYPHS.get(digits[i])!, 5]);
    }
    const columns = cells.reduce((n, [, cols]) => n + cols + 1, -1);
    let x = C - ((columns - 1) * pitch) / 2;
    for (const [g, cols] of cells) {
      glyph(c, g, cols, x, y0, pitch, r, lit);
      x += (cols + 1) * pitch;
    }
  }

  function draw() {
    if (!ctx || !size) return;
    const c = ctx;
    const [R, G, B] = RGB[color];
    const valid = Number.isFinite(frame.ms);
    const p = valid ? zonedParts(frame.ms, tz, scratch) : null;
    const k = size / 400;
    c.setTransform(k, 0, 0, k, 0, 0);
    c.clearRect(0, 0, 400, 400);
    const pad = (n: number) => (n < 10 ? '0' : '') + n;
    const blank = seconds ? '      ' : '    ';
    const digits = p ? pad(p.hour) + pad(p.minute) + (seconds ? pad(p.second) : '') : blank;
    const line = p ? `${WD[p.weekday - 1]} ${p.day} ${MON[p.month - 1]}` : '';
    const lastLit = p && seconds ? p.second : -1;

    for (const lit of [false, true]) {
      c.beginPath();
      for (let i = 0; i < 60; i++) if (i <= lastLit === lit) dot(c, ring[2 * i], ring[2 * i + 1], RING_DOT);
      clockRow(c, digits, lit);
      text(c, line, 232, 4.6, 1.9, lit);
      // Device time (not yet corrected) is drawn at half brightness.
      c.fillStyle = lit ? `rgba(${R},${G},${B},${frame.corrected ? 1 : 0.5})` : `rgba(${R},${G},${B},0.13)`;
      c.fill();
    }
    // Quarter markers: always lit, full brightness.
    c.beginPath();
    for (let q = 0; q < 4; q++) dot(c, marks[2 * q], marks[2 * q + 1], RING_DOT);
    c.fillStyle = `rgb(${R},${G},${B})`;
    c.fill();
  }

  // Runs every frame (frame.ms changes), but redraws only when something
  // shown changes; the comparison allocates nothing.
  let lastSec = NaN;
  let lastCorrected = false;
  let lastColor = '';
  let lastSeconds = true;
  let lastTz = '';
  $effect(() => {
    const sec = Number.isFinite(frame.ms) ? Math.floor(frame.ms / 1000) : -1;
    if (sec === lastSec && frame.corrected === lastCorrected && color === lastColor && seconds === lastSeconds && tz === lastTz)
      return;
    lastSec = sec;
    lastCorrected = frame.corrected;
    lastColor = color;
    lastSeconds = seconds;
    lastTz = tz;
    draw();
  });

  onMount(() => {
    const el = canvas!;
    ctx = el.getContext('2d');
    const fit = () => {
      const px = Math.max(1, Math.round(el.clientWidth * (window.devicePixelRatio || 1)));
      if (px === size) return;
      el.width = el.height = px;
      size = px;
      draw();
    };
    const ro = new ResizeObserver(fit);
    ro.observe(el);
    // A devicePixelRatio change (zoom, moving to another screen) does not
    // resize the element; watch the current resolution and re-arm on change.
    let mq: MediaQueryList | null = null;
    const onDpr = () => {
      mq?.removeEventListener('change', onDpr);
      mq = window.matchMedia(`(resolution: ${window.devicePixelRatio || 1}dppx)`);
      mq.addEventListener('change', onDpr);
      fit();
    };
    onDpr();
    return () => {
      ro.disconnect();
      mq?.removeEventListener('change', onDpr);
    };
  });

  const zone = $derived(Number.isFinite(frame.ms) ? zoneLabel(zoneInfo(frame.ms, tz)) : tz);
  // Fallback content for assistive technology, updated once per minute.
  const minute = $derived(Number.isFinite(frame.ms) ? Math.floor(frame.ms / 60_000) : NaN);
  const ariaText = $derived.by(() => {
    if (Number.isNaN(minute)) return '';
    const p = zonedParts(minute * 60_000, tz, utcParts(0));
    return `${String(p.hour).padStart(2, '0')}:${String(p.minute).padStart(2, '0')}, ${WD[p.weekday - 1]} ${p.day} ${MON[p.month - 1]}`;
  });
</script>

<figure class="led">
  <canvas bind:this={canvas} data-testid="led" data-color={color} aria-label="LED dot-matrix clock">{ariaText}</canvas>
  <figcaption>{zone}</figcaption>
</figure>

<style>
  .led {
    margin: 0;
    width: 100%;
  }
  canvas {
    display: block;
    width: 100%;
    aspect-ratio: 1;
    background: #050607;
    border: 1px solid var(--rule);
  }
  figcaption {
    margin-top: 0.4rem;
    color: var(--text-muted);
    text-align: center;
  }
</style>
