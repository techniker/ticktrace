<script lang="ts">
  // The latest sample of a server: θ ± u, Δ against the comparison base,
  // the protocol fields and the θ chart of the last hour with its ± u band.
  // `variant` card: the compact dashboard form (LI only when it warns, the
  // last-seen time is in the card head); page: the server page's Live
  // panel (every field, a taller chart).
  import type { CardData, ServerInfo } from '../api';
  import { latestDelta, latestSample, sortByT } from '../card';
  import CardChart from '../charts/CardChart.svelte';
  import { thetaSeries } from '../charts/card';
  import { formatRange, formatSig, formatUncertain, liMeaning, nsToMs, relTime, utcString } from '../format';

  let {
    server,
    data,
    now,
    variant = 'card',
  }: { server: ServerInfo; data: CardData | null; now: number; variant?: 'card' | 'page' } = $props();

  const samples = $derived(data?.samples ? sortByT(data.samples) : []);
  const last = $derived(latestSample(samples));
  const lastMs = $derived(last ? nsToMs(last.t_ns) : 0);
  const delta = $derived(latestDelta(server, data?.comparison ?? null));
  const theta = $derived(thetaSeries(samples, server.interval_s));
  // The range is shown at the resolution of the largest u in the window.
  const thetaRange = $derived(
    samples.length > 0
      ? formatRange(
          Math.min(...samples.map((s) => s.offset_ns)),
          Math.max(...samples.map((s) => s.offset_ns)),
          Math.max(...samples.map((s) => s.uncertainty_ns)),
        )
      : '',
  );
  /** The chart window: the last hour of the device clock (the API's range). */
  const xMax = $derived(now / 1000);
  const xMin = $derived(xMax - 3600);
  const page = $derived(variant === 'page');
</script>

{#if data === null}
  <div class="loading" aria-busy="true">
    <span class="skeleton w-60"></span><span class="skeleton w-40"></span><span class="skeleton w-80"></span>
    <span class="sr-only">Loading…</span>
  </div>
{:else if data.samples === null}
  <p class="muted" data-testid="samples-unavailable">Samples unavailable: the request failed.</p>
{:else if last === null}
  <p class="muted" data-testid="no-sample">No sample in the last hour.</p>
{:else}
  <div class="readout" class:page>
    <div class="theta">
      <span class="sym" title="offset θ ± u, u = δ/2">θ</span>
      <span data-testid="theta">{formatUncertain(last.offset_ns, last.uncertainty_ns).text}</span>
    </div>
    <p class="delta">
      <span data-testid="delta" title={delta.title}>{delta.text}</span>
      {#if delta.mode}<span class="mode" data-testid="delta-mode">{delta.mode}</span>{/if}
    </p>
  </div>
  <dl class="kv keep fields">
    <dt title="round-trip delay">δ</dt>
    <dd data-testid="delay">{formatSig(last.delay_ns)}</dd>
    <dt title="root delay / 2 + root dispersion, as the server reports them">root distance</dt>
    <dd data-testid="rootdist">{formatSig(last.root_delay_ns / 2 + last.root_disp_ns)}</dd>
    <dt>stratum</dt>
    <dd data-testid="stratum">{last.stratum}</dd>
    {#if page || last.li !== 0}
      <dt>LI</dt>
      <dd data-testid="li">{last.li} ({liMeaning(last.li)})</dd>
    {/if}
    <dt>refid</dt>
    <dd data-testid="refid">{last.refid || '—'}{last.refid_meaning ? ` — ${last.refid_meaning}` : ''}</dd>
    {#if page}
      <dt>last seen</dt>
      <dd data-testid="last-seen" title={utcString(lastMs)}>
        {relTime(lastMs, now)}<span class="sub nw">{utcString(lastMs)}</span>
      </dd>
    {/if}
  </dl>
  <figure class="graph">
    <CardChart
      series={theta}
      {xMin}
      {xMax}
      height={page ? 160 : 120}
      testid="spark-theta"
      label="Offset θ ± u over the last hour, {thetaRange}"
    />
    <figcaption data-testid="theta-caption" title="line: θ per sample; shaded: θ ± u, u = δ/2">
      θ ± u, last hour (UTC): {thetaRange}
    </figcaption>
  </figure>
{/if}

<style>
  .loading {
    padding: var(--sp-2) 0;
  }
  .readout {
    margin-bottom: var(--sp-3);
  }
  .theta {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-3);
    font-size: 1.35rem;
    font-weight: 600;
    line-height: 1.3;
  }
  .page .theta {
    font-size: var(--fs-hero);
  }
  .sym {
    color: var(--text-muted);
    font-weight: 400;
  }
  .delta {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: 0 var(--sp-3);
    margin: var(--sp-1) 0 0;
  }
  .mode {
    color: var(--text-muted);
    font-size: var(--fs-sm);
  }
  .fields {
    font-size: var(--fs-sm);
  }
  .fields dt {
    white-space: nowrap;
  }
  .sub {
    display: block;
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .graph {
    margin: auto 0 0;
    padding-top: var(--sp-3);
  }
  figcaption {
    margin-top: var(--sp-1);
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
</style>
