<script lang="ts" generics="T extends string">
  // One segmented control for every option group: buttons with
  // aria-pressed (mode "pressed") or native radios (mode "radio", so arrow
  // keys and screen readers work as usual). It wraps instead of
  // overflowing; below 720 px each segment is 44 px tall.
  let {
    options,
    value = $bindable(),
    label,
    mode = 'pressed',
    name,
    testid,
    onchange,
  }: {
    options: readonly { value: T; label: string }[];
    value: T;
    label: string;
    mode?: 'pressed' | 'radio';
    /** The radio group name (mode "radio"). */
    name?: string;
    testid?: string;
    onchange?: (v: T) => void;
  } = $props();

  function pick(v: T) {
    value = v;
    onchange?.(v);
  }
</script>

{#if mode === 'radio'}
  <div class="seg" role="radiogroup" aria-label={label} data-testid={testid}>
    {#each options as o (o.value)}
      <label class:on={value === o.value}>
        <input type="radio" name={name ?? label} value={o.value} checked={value === o.value} onchange={() => pick(o.value)} />
        <span>{o.label}</span>
      </label>
    {/each}
  </div>
{:else}
  <div class="seg" role="group" aria-label={label} data-testid={testid}>
    {#each options as o (o.value)}
      <button type="button" aria-pressed={value === o.value} onclick={() => pick(o.value)}>{o.label}</button>
    {/each}
  </div>
{/if}
