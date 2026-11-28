<script lang="ts">
  // Header theme switch: system / dark / light as a labelled radio group
  // (native radios, so arrow keys and screen readers work as usual). The
  // choice is kept per browser; when storage is unavailable it lasts for
  // this page only.
  import { applyTheme, browserStorage, readChoice, writeChoice, type ThemeChoice } from './theme';
  import Segmented from './ui/Segmented.svelte';

  const OPTIONS: { value: ThemeChoice; label: string }[] = [
    { value: 'system', label: 'System' },
    { value: 'dark', label: 'Dark' },
    { value: 'light', label: 'Light' },
  ];

  let choice = $state<ThemeChoice>(readChoice());

  function pick(c: ThemeChoice) {
    writeChoice(browserStorage, c);
    applyTheme(document.documentElement, c);
  }
</script>

<Segmented options={OPTIONS} bind:value={choice} label="Theme" mode="radio" name="theme" testid="theme-toggle" onchange={pick} />
