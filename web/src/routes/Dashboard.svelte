<script lang="ts">
  import { onMount } from 'svelte';
  import ClockHero from '../lib/ClockHero.svelte';
  import Content from '../lib/Content.svelte';
  import RefreshNote from '../lib/RefreshNote.svelte';
  import ServerCard from '../lib/ServerCard.svelte';
  import { Cards } from '../lib/cards.svelte';
  import GraphSection from '../lib/charts/GraphSection.svelte';

  const cards = new Cards();
  onMount(() => cards.start());
</script>

<section>
  <ClockHero />
  <h2 class="heading">Servers</h2>
  <RefreshNote error={cards.error} okAt={cards.okAt} />
  {#if cards.servers === null && cards.error}
    <!-- the note above says it -->
  {:else if cards.servers === null}
    <p class="note">Loading servers…</p>
  {:else if cards.servers.length === 0}
    <p class="note">No public servers yet.</p>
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
  .heading {
    font-size: 1rem;
    margin: 2rem 0 0.75rem;
    padding-bottom: 0.4rem;
    border-bottom: 1px solid var(--rule);
  }
  /* Collapsed cards in a row stretch to the same height, so no empty area
     is left below a shorter card. An expanded card (device details open)
     takes the whole row; dense flow lets the following cards fill the
     holes before it, so reading order is left to right, then down, except
     that a card can move up past an expanded one. */
  .cards {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(min(100%, 26rem), 1fr));
    grid-auto-flow: row dense;
    gap: 1rem;
    align-items: stretch;
  }
  .cards > :global(.card.expanded) {
    grid-column: 1 / -1;
  }
  @media (max-width: 719.98px) {
    .cards {
      grid-template-columns: minmax(0, 1fr);
    }
  }
  .note {
    color: var(--text-muted);
    border: 1px solid var(--rule);
    background: var(--surface);
    padding: 1rem;
  }
</style>
