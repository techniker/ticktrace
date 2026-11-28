<script lang="ts">
  // The server page's device status grid: one row per fact (label left,
  // value right), states with their swatch, metrics with a meter where it
  // applies. 4 columns from 1100 px, 2 from 720 px, 1 on phones.
  import type { Fact } from '../devicefacts';
  import { toneShape } from '../status';

  let { facts }: { facts: Fact[] } = $props();
</script>

<dl class="ds" data-testid="device-status" aria-label="Device status">
  {#each facts as f (f.key)}
    <div class="row" data-testid={f.testid} title={f.title}>
      <dt>{f.label}</dt>
      <dd class:tone-ok={f.tone === 'ok'} class:tone-warn={f.tone === 'warn'} class:tone-bad={f.tone === 'bad'}>
        {#if f.tone !== null}<span class="swatch" data-shape={toneShape(f.tone)} aria-hidden="true"></span>{/if}
        <span class="v" data-testid={f.valueTestid}>{f.value}</span>
        {#if f.meter !== undefined}<span class="meter" aria-hidden="true"><span style:width="{f.meter}%"></span></span>{/if}
      </dd>
    </div>
  {/each}
</dl>

<style>
  .ds {
    display: grid;
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: var(--sp-2) var(--sp-4);
    margin: 0;
  }
  @media (max-width: 1099.98px) {
    .ds {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
  @media (max-width: 719.98px) {
    .ds {
      grid-template-columns: minmax(0, 1fr);
      gap: 0;
    }
  }
  .row {
    display: flex;
    flex-direction: column;
    gap: 0.1rem;
    min-width: 0;
    padding: var(--sp-2) var(--sp-3);
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    background: var(--surface-2);
  }
  dt {
    color: var(--text-muted);
    font-size: var(--fs-xs);
    letter-spacing: 0.03em;
    text-transform: uppercase;
  }
  dd {
    display: flex;
    align-items: center;
    gap: var(--sp-2);
    margin: 0;
    min-width: 0;
  }
  .v {
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .meter {
    width: 3.5rem;
  }
  @media (max-width: 719.98px) {
    .row {
      flex-direction: row;
      align-items: center;
      justify-content: space-between;
      gap: var(--sp-3);
      min-height: var(--tap);
      padding: var(--sp-1) 0;
      border: 0;
      border-bottom: 1px solid var(--rule);
      border-radius: 0;
      background: none;
    }
    .row:last-child {
      border-bottom: 0;
    }
    dt {
      flex: none;
      font-size: var(--fs-sm);
      letter-spacing: 0;
      text-transform: none;
    }
    dd {
      justify-content: flex-end;
      text-align: right;
    }
  }
</style>
