<script lang="ts">
  import { onMount } from 'svelte';
  import ClockHero from '../lib/ClockHero.svelte';
  import Content from '../lib/Content.svelte';
  import RefreshNote from '../lib/RefreshNote.svelte';
  import ServerCard from '../lib/ServerCard.svelte';
  import { Cards } from '../lib/cards.svelte';
  import GraphSection from '../lib/charts/GraphSection.svelte';
  import EmptyState from '../lib/ui/EmptyState.svelte';
  import SectionHeader from '../lib/ui/SectionHeader.svelte';

  const cards = new Cards();
  onMount(() => cards.start());
</script>

<section>
  <ClockHero />
  <SectionHeader title="Servers" />
  <RefreshNote error={cards.error} okAt={cards.okAt} onretry={() => void cards.refresh()} />
  {#if cards.servers === null && cards.error}
    <!-- the note above says it -->
  {:else if cards.servers === null}
    <div class="cards" aria-busy="true" data-testid="cards-loading">
      {#each [0, 1, 2] as i (i)}
        <div class="panel skel-card">
          <span class="skeleton w-60"></span>
          <span class="skeleton w-40"></span>
          <span class="skeleton w-80"></span>
          <span class="skeleton w-60"></span>
          <span class="skeleton tall"></span>
        </div>
      {/each}
      <span class="sr-only" role="status">Loading servers…</span>
    </div>
  {:else if cards.servers.length === 0}
    <EmptyState title="No public servers yet" level={2}>The operator has not made any server public.</EmptyState>
  {:else}
    <div class="cards" data-testid="cards">
      {#each cards.servers as s (s.id)}
        <ServerCard server={s} data={cards.data[s.id] ?? null} now={cards.now} />
      {/each}
    </div>
    <GraphSection servers={cards.servers} selectable />
  {/if}
  <Content />
</section>

<style>
  /* Cards in a row stretch to the same height; inside each card the chart
     and chips sit at the bottom, so short cards align their charts. */
  .cards {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 22rem), 1fr));
    gap: var(--sp-4);
    align-items: stretch;
  }
  /* An open card (device section) takes the whole row; dense flow lets the
     following cards fill the gaps before it. */
  @media (min-width: 720px) {
    .cards {
      grid-auto-flow: row dense;
    }
    .cards > :global(.card.expanded) {
      grid-column: 1 / -1;
    }
  }
  .skel-card {
    min-height: 280px;
  }
</style>
