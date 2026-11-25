// Click-to-enlarge state for a chart: a plain click or Enter/Space toggles;
// a pointer that travelled (a drag-zoom) is not a click.

export function nextEnlarged(current: boolean, _via: 'click' | 'key'): boolean {
  return !current;
}

const CLICK_SLOP_PX = 4;

export function isClick(down: [number, number] | null, up: [number, number]): boolean {
  if (down === null) return true;
  return Math.hypot(up[0] - down[0], up[1] - down[1]) <= CLICK_SLOP_PX;
}
