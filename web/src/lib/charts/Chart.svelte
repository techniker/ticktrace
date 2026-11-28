<script lang="ts">
  // One uPlot chart. `make` turns the current theme into the chart options;
  // the chart is built when uPlot has loaded and rebuilt when `make` changes
  // or the theme changes (colours are re-read). New `data` (and x window) go
  // in with setData. The instance is destroyed on unmount. Time charts show
  // UTC. data-gaps / data-points describe the data for tests and assistive
  // text: breaks inserted for missing measurements, and measured points.
  // Legend: filled swatches in the series colour (outlined and dashed for a
  // dashed series); a click, or Enter / Space on a focused entry, hides or
  // shows the series (the y scale refits to the visible ones), and that
  // choice survives a rebuild (theme, new series list) by series label.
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
  // The cursor is on the plot: the legend shows the values at it.
  let hovering = $state(false);
  let down: [number, number] | null = null;
  let UPlot = $state.raw<typeof uPlot | null>(null);
  let themeTick = $state(0);
  let plot: uPlot | null = null;
  let range: [number, number] | null = null;
  /** Labels of the series hidden from the legend by the reader. */
  const userHidden = new Set<string>();
  let pointer = '';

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
    // A tap on the plot shows the cursor tooltip there; elsewhere (axes,
    // title) it enlarges as before.
    if (pointer === 'touch' && (e.target as Element).closest('.u-over')) return;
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
      const seriesLabel = (s: uPlot.Series) => (typeof s.label === 'string' ? s.label : '');
      const stroke = (u: uPlot, i: number) => {
        const st = u.series[i].stroke;
        const c = typeof st === 'function' ? st(u, i) : st;
        return typeof c === 'string' ? c : '';
      };
      const dashed = (u: uPlot, i: number) => (u.series[i].dash?.length ?? 0) > 0;
      const opts: uPlot.Options = {
        ...spec,
        scales,
        width: width(),
        height: plotHeight(),
        tzDate: (ts) => U.tzDate(new Date(ts * 1e3), 'Etc/UTC'),
        legend: {
          ...spec.legend,
          markers: {
            width: (u, i) => (dashed(u, i) ? 2 : 0),
            dash: (u, i) => (dashed(u, i) ? 'dashed' : 'solid'),
            stroke: (u, i) => stroke(u, i),
            fill: (u, i) => (dashed(u, i) ? 'transparent' : stroke(u, i)),
          },
        },
        hooks: {
          ...spec.hooks,
          setSeries: [
            ...(spec.hooks?.setSeries ?? []),
            (u, si, o) => {
              if (si === null || o.show == null || hideLegend.includes(si)) return;
              const name = seriesLabel(u.series[si]);
              if (o.show) userHidden.delete(name);
              else userHidden.add(name);
              rows[si]?.querySelector('th')?.setAttribute('aria-pressed', String(o.show));
            },
          ],
        },
      };
      plot = new U(opts, data, el);
      const rows = plot.root.querySelectorAll<HTMLElement>('.u-legend .u-series');
      for (const i of hideLegend) if (rows[i]) rows[i].style.display = 'none';
      const p = plot;
      rows.forEach((row, i) => {
        const th = row.querySelector('th');
        if (i === 0 || !th || hideLegend.includes(i)) return;
        th.tabIndex = 0;
        th.setAttribute('role', 'button');
        th.setAttribute('aria-pressed', String(p.series[i].show !== false));
        th.title = 'Show or hide this series';
        th.addEventListener('keydown', (e) => {
          if (e.key !== 'Enter' && e.key !== ' ') return;
          e.preventDefault();
          th.click();
        });
      });
      const hiddenNow = [...userHidden];
      p.series.forEach((s, i) => {
        if (i > 0 && !hideLegend.includes(i) && hiddenNow.includes(seriesLabel(s))) p.setSeries(i, { show: false });
      });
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
    class:hovering
    bind:this={el}
    data-testid="chart"
    data-gaps={gaps}
    data-points={points}
    data-title={label}
    role="button"
    tabindex="0"
    aria-label={`${enlarged ? 'Shrink graph' : 'Enlarge graph'}: ${label}`}
    aria-expanded={enlarged}
    onpointermove={(e) => (hovering = !!(e.target as Element).closest?.('.u-over'))}
    onpointerleave={() => (hovering = false)}
    onpointerdown={(e) => {
      down = [e.clientX, e.clientY];
      pointer = e.pointerType;
    }}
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
    border: 1px solid var(--rule);
    border-radius: var(--radius);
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
    font-size: var(--fs-xs);
    text-align: left;
  }
  /* Without the cursor on the plot the legend is the series toggles only:
     the time row and the value cells are kept (no reflow) but not shown. */
  .chart:not(.hovering) :global(.u-legend .u-value),
  .chart:not(.hovering) :global(.u-legend .u-series:first-child) {
    visibility: hidden;
  }
  .chart :global(.u-legend .u-series > th) {
    cursor: pointer;
  }
  @media (max-width: 719.98px) {
    .chart :global(.u-legend .u-series > th) {
      height: var(--tap);
      padding-right: var(--sp-3);
    }
  }
  .chart :global(.u-legend .u-marker) {
    border-radius: 2px;
  }
  .chart :global(.u-legend th:focus-visible) {
    outline: 2px solid var(--accent);
    outline-offset: 1px;
  }
  /* The cursor: a vertical line in the theme's muted text colour. */
  .chart :global(.u-cursor-x) {
    border-right: 1px solid var(--text-muted);
  }
  .chart :global(.tt) {
    position: absolute;
    left: 0;
    top: 0;
    z-index: 10;
    pointer-events: none;
    max-width: 100%;
    padding: 0.4rem 0.55rem;
    background: var(--surface);
    color: var(--text);
    border: 1px solid var(--rule);
    border-radius: 4px;
    box-shadow: 0 2px 8px color-mix(in srgb, var(--bg) 60%, transparent);
    font-size: 0.75rem;
    line-height: 1.35;
    white-space: nowrap;
  }
  .chart :global(.tt-time) {
    color: var(--text-muted);
    margin-bottom: 0.2rem;
    font-variant-numeric: tabular-nums;
  }
  .chart :global(.tt-row) {
    display: flex;
    align-items: baseline;
    gap: 0.4rem;
  }
  .chart :global(.tt-swatch) {
    flex: none;
    width: 0.7rem;
    height: 0.7rem;
    border-radius: 2px;
    align-self: center;
  }
  .chart :global(.tt-swatch.tt-dashed) {
    border: 2px dashed;
  }
  .chart :global(.tt-name) {
    overflow: hidden;
    text-overflow: ellipsis;
    min-width: 0;
  }
  .chart :global(.tt-compact .tt-name) {
    display: none;
  }
  .chart :global(.tt-value) {
    margin-left: auto;
    padding-left: 0.6rem;
    font-variant-numeric: tabular-nums;
  }
  .chart :global(.tt-extra) {
    color: var(--text-muted);
    font-variant-numeric: tabular-nums;
  }
</style>
