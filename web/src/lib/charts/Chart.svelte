<script lang="ts">
  // One uPlot chart. `make` turns the current theme into the chart options;
  // the chart is built when uPlot has loaded and rebuilt when `make` changes
  // or the theme changes (colours are re-read). New `data` (and x window) go
  // in with setData. The instance is destroyed on unmount. Time charts show
  // UTC. data-gaps / data-points describe the data for tests and assistive
  // text: breaks inserted for missing measurements, and measured points.
  import { onMount, untrack } from 'svelte';
  import type uPlot from 'uplot';
  import 'uplot/dist/uPlot.min.css';
  import { chartTheme, onThemeChange, type ChartTheme } from '../palette';
  import { nextEnlarged, isClick } from './enlarge';

  type Spec = Omit<uPlot.Options, 'width' | 'height'>;

  let {
    make,
    data,
    xRange = null,
    hideLegend = [],
    height = 200,
    gaps = 0,
    points = 0,
    label,
  }: {
    make: (t: ChartTheme) => Spec;
    data: uPlot.AlignedData;
    /** The x window (Unix s) for time charts; the whole window is shown even where it has no data. */
    xRange?: [number, number] | null;
    /** Series indices whose legend row is hidden (band edges). */
    hideLegend?: number[];
    height?: number;
    gaps?: number;
    points?: number;
    label: string;
  } = $props();

  let el: HTMLDivElement;
  let slot: HTMLDivElement;
  let enlarged = $state(false);
  let down: [number, number] | null = null;
  let UPlot = $state.raw<typeof uPlot | null>(null);
  let themeTick = $state(0);
  let plot: uPlot | null = null;
  let range: [number, number] | null = null;

  const width = () => Math.max(el.clientWidth, 160);
  // Enlarged: the chart fills the overlay; what the title and the legend
  // take is subtracted so uPlot gets the room left for the plot.
  const plotHeight = () => {
    if (!enlarged || !plot) return height;
    const legend = plot.root.querySelector<HTMLElement>('.u-legend')?.offsetHeight ?? 0;
    return Math.max(el.clientHeight - plot.root.offsetTop - legend - 16, 160);
  };
  const resize = () => plot?.setSize({ width: width(), height: plotHeight() });

  function toggle(to: boolean) {
    if (to === enlarged) return;
    // Enlarged, the chart leaves the flow: the slot keeps the height it had
    // (plot and legend) so the page does not jump; shrunk, it follows the
    // chart again, so the legend never runs into what comes below.
    slot.style.height = to ? `${slot.offsetHeight}px` : '';
    enlarged = to;
    document.documentElement.classList.toggle('chart-lock', to);
    el.focus();
  }
  const onKey = (e: KeyboardEvent) => {
    if (e.key === 'Escape' && enlarged) toggle(false);
  };
  function onClick(e: MouseEvent) {
    const moved = !isClick(down, [e.clientX, e.clientY]);
    down = null;
    if (moved || (e.target as Element).closest('.u-legend')) return;
    toggle(nextEnlarged(enlarged, 'click'));
  }
  function onKeyDown(e: KeyboardEvent) {
    if (e.target === el && (e.key === 'Enter' || e.key === ' ')) {
      e.preventDefault();
      toggle(nextEnlarged(enlarged, 'key'));
    }
  }

  onMount(() => {
    let alive = true;
    void import('uplot').then((m) => {
      if (alive) UPlot = m.default;
    });
    const off = onThemeChange(() => themeTick++);
    // Room for the plot until uPlot has loaded; the legend adds to it.
    slot.style.minHeight = `${height}px`;
    window.addEventListener('keydown', onKey);
    const ro = new ResizeObserver(resize);
    ro.observe(el);
    return () => {
      alive = false;
      window.removeEventListener('keydown', onKey);
      document.documentElement.classList.remove('chart-lock');
      off();
      ro.disconnect();
      plot?.destroy();
      plot = null;
    };
  });

  $effect(() => {
    const U = UPlot;
    const mk = make;
    void themeTick;
    if (!U) return;
    untrack(() => {
      plot?.destroy();
      const spec = mk(chartTheme(el));
      range = xRange;
      const scales = { ...spec.scales };
      if (scales.x?.time !== false && xRange !== null) {
        scales.x = {
          ...scales.x,
          time: true,
          range: (_u, mn, mx) => range ?? [mn, mx],
        };
      }
      const opts: uPlot.Options = {
        ...spec,
        scales,
        width: width(),
        height: plotHeight(),
        tzDate: (ts) => U.tzDate(new Date(ts * 1e3), 'Etc/UTC'),
      };
      plot = new U(opts, data, el);
      const rows = plot.root.querySelectorAll<HTMLElement>('.u-legend .u-series');
      for (const i of hideLegend) if (rows[i]) rows[i].style.display = 'none';
    });
  });

  $effect(() => {
    const d = data;
    const xr = xRange;
    untrack(() => {
      range = xr;
      plot?.setData(d);
    });
  });
</script>

<div class="slot" bind:this={slot}>
  {#if enlarged}<div class="backdrop" data-testid="chart-backdrop" onclick={() => toggle(false)} role="presentation"></div>{/if}
  <div
    class="chart"
    class:enlarged
    bind:this={el}
    data-testid="chart"
    data-gaps={gaps}
    data-points={points}
    data-title={label}
    role="button"
    tabindex="0"
    aria-label={`${enlarged ? 'Shrink graph' : 'Enlarge graph'}: ${label}`}
    aria-expanded={enlarged}
    onpointerdown={(e) => (down = [e.clientX, e.clientY])}
    onclick={onClick}
    onkeydown={onKeyDown}
  ></div>
</div>

<style>
  .slot {
    width: 100%;
    min-width: 0;
  }
  .backdrop {
    position: fixed;
    inset: 0;
    z-index: 1000;
    background: color-mix(in srgb, var(--bg) 80%, transparent);
  }
  .chart {
    cursor: zoom-in;
    width: 100%;
    min-width: 0;
    overflow: hidden;
    font-size: 0.8rem;
  }
  .chart.enlarged {
    position: fixed;
    inset: 1rem;
    width: auto;
    z-index: 1001;
    padding: 0.75rem 1rem;
    overflow: auto;
    background: var(--bg);
    border: 1px solid var(--border, currentColor);
    cursor: zoom-out;
  }
  .chart.enlarged::before {
    content: attr(data-title);
    display: block;
    height: 1.6rem;
    line-height: 1.6rem;
    font-size: 1rem;
    overflow: hidden;
    white-space: nowrap;
    text-overflow: ellipsis;
  }
  :global(html.chart-lock) {
    overflow: hidden;
  }
  .chart :global(.u-legend) {
    font-size: 0.78rem;
    text-align: left;
  }
  .chart :global(.u-legend .u-marker) {
    border-radius: 0;
  }
</style>
