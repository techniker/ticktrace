<script lang="ts">
  // Header theme switch: system / dark / light as a labelled radio group
  // (native radios, so arrow keys and screen readers work as usual). The
  // choice is kept per browser; when storage is unavailable it lasts for
  // this page only.
  import { applyTheme, browserStorage, readChoice, writeChoice, type ThemeChoice } from './theme';

  const OPTIONS: { value: ThemeChoice; label: string }[] = [
    { value: 'system', label: 'System' },
    { value: 'dark', label: 'Dark' },
    { value: 'light', label: 'Light' },
  ];

  let choice = $state<ThemeChoice>(readChoice());

  function pick(c: ThemeChoice) {
    choice = c;
    writeChoice(browserStorage, c);
    applyTheme(document.documentElement, c);
  }
</script>

<div class="toggle" role="radiogroup" aria-label="Theme" data-testid="theme-toggle">
  {#each OPTIONS as o (o.value)}
    <label class:on={choice === o.value}>
      <input
        type="radio"
        name="theme"
        value={o.value}
        checked={choice === o.value}
        onchange={() => pick(o.value)}
      />
      <span>{o.label}</span>
    </label>
  {/each}
</div>

<style>
  .toggle {
    display: inline-flex;
    border: 1px solid var(--rule);
    font-size: 0.8rem;
  }
  label {
    position: relative;
    padding: 0.2rem 0.6rem;
    color: var(--text-muted);
    cursor: pointer;
  }
  label + label {
    border-left: 1px solid var(--rule);
  }
  label.on {
    color: var(--text);
    background: var(--surface-2);
  }
  input {
    position: absolute;
    opacity: 0;
    inset: 0;
    margin: 0;
    cursor: pointer;
  }
  label:has(input:focus-visible) {
    outline: 2px solid var(--accent);
    outline-offset: 2px;
  }
</style>
