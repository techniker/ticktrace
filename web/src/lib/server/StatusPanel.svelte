<script lang="ts">
  // The server page's Status panel: the reason and times of the current
  // status (its badge, with the limits within uncertainty, is in the page
  // head), the 7-day bar and the list of
  // changes, the newest five unless the reader asks for all.
  import type { Status } from '../api';
  import { nsToMs, utcString } from '../format';
  import { statusLabel, statusTone, toneShape } from '../status';
  import { rows, segments } from '../timeline';

  let { status, now }: { status: Status | null; now: number } = $props();

  const LIMIT = 5;
  let all = $state(false);
  const segs = $derived(status ? segments(status.timeline, now) : []);
  const changes = $derived(status ? rows(status.timeline, now) : []);
  const shown = $derived(all || changes.length <= LIMIT ? changes : changes.slice(-LIMIT));
</script>

<section class="panel status" data-testid="status-detail" aria-labelledby="status-h">
  <div class="panel-head">
    <div class="title"><h2 id="status-h">Status</h2></div>
  </div>
  {#if !status}
    <p class="muted">Status unavailable.</p>
  {:else}
    {#if status.reason}<p class="reason" data-testid="reason">{status.reason}</p>{/if}
    <dl class="kv times">
      {#if status.since_ns && status.state !== 'disabled'}
        <dt>state</dt>
        <dd data-testid="since">since <span class="nw">{utcString(nsToMs(status.since_ns))}</span></dd>
      {/if}
      {#if status.as_of_ns}
        <dt>evaluated</dt>
        <dd data-testid="as-of">for the cycle of <span class="nw">{utcString(nsToMs(status.as_of_ns))}</span></dd>
      {/if}
    </dl>

    <p class="group-label">Last 7 days</p>
    <div class="bar" data-testid="timeline-bar" role="img" aria-label="Status over the last 7 days; the list below names each change">
      {#each segs as s, i (i)}
        <span
          class="seg tone-{s.state === null ? 'unknown' : statusTone(s.state)}"
          data-state={s.state ?? 'unknown'}
          style:width="{s.pct}%"
          title="{s.state === null ? 'unknown' : statusLabel(s.state)}: {utcString(s.fromMs)} – {utcString(s.toMs)}"
        ></span>
      {/each}
    </div>
    <div class="axis"><span>7 days ago</span><span>now</span></div>
    {#if segs.some((s) => s.state === null)}
      <p class="muted small-note">Blank: no status recorded for that stretch.</p>
    {/if}
    {#if status.timeline.length === 0}
      <p class="muted">No status change recorded in the last 7 days.</p>
    {:else}
      <ol class="changes">
        {#each shown as ev, i (i)}
          <li data-testid={ev.opening ? 'timeline-opening' : 'timeline-entry'}>
            <time class="nw" datetime={new Date(ev.ms).toISOString()}>{utcString(ev.ms)}</time>
            <span class="label tone-{statusTone(ev.state)}"
              ><span class="swatch" data-shape={toneShape(statusTone(ev.state))} aria-hidden="true"></span>{statusLabel(ev.state)}</span
            >
            {#if ev.opening}<span class="muted">(in force at window start)</span>{/if}
            {#if ev.reason}<span class="muted why">{ev.reason}</span>{/if}
          </li>
        {/each}
      </ol>
      {#if changes.length > LIMIT}
        <button type="button" class="btn more" data-kind="plain" onclick={() => (all = !all)} data-testid="timeline-all">
          {all ? `Show the latest ${LIMIT}` : `Show all ${changes.length} changes`}
        </button>
      {/if}
    {/if}
  {/if}
</section>

<style>
  .reason {
    margin: 0 0 var(--sp-2);
    font-weight: 600;
  }
  .times {
    margin-bottom: var(--sp-4);
    font-size: var(--fs-sm);
  }
  .bar {
    display: flex;
    height: 1.5rem;
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    background: var(--surface-2);
    overflow: hidden;
  }
  .seg {
    display: block;
    height: 100%;
    min-width: 1px;
  }
  .seg.tone-ok {
    background: var(--ok);
  }
  .seg.tone-warn {
    background: var(--warn);
  }
  .seg.tone-bad {
    background: var(--bad);
  }
  .seg.tone-none {
    background: var(--text-muted);
  }
  .seg.tone-unknown {
    background: transparent;
  }
  .axis {
    display: flex;
    justify-content: space-between;
    margin-top: var(--sp-1);
    color: var(--text-muted);
    font-size: var(--fs-xs);
  }
  .small-note {
    margin: var(--sp-1) 0 0;
    font-size: var(--fs-xs);
  }
  .changes {
    display: grid;
    margin: var(--sp-3) 0 0;
    padding: 0;
    list-style: none;
    font-size: var(--fs-sm);
  }
  .changes li {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-3);
    padding: var(--sp-2) 0;
    border-top: 1px solid var(--rule);
  }
  .why {
    flex-basis: 100%;
  }
  .label {
    display: inline-flex;
    align-items: center;
    gap: var(--sp-2);
  }
  .more {
    align-self: flex-start;
    margin-top: var(--sp-2);
  }
</style>
