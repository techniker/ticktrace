<script lang="ts">
  import Segmented from '../ui/Segmented.svelte';
  import { RANGES, type RangeKey } from './ranges';

  let { value = $bindable(), label = 'Time range' }: { value: RangeKey; label?: string } = $props();
  const OPTIONS = RANGES.map((r) => ({ value: r, label: r }));
</script>

<Segmented options={OPTIONS} bind:value {label} />
