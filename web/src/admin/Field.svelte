<script lang="ts" module>
  /** What Field hands to its control: spread it onto the input, select or textarea. */
  export interface FieldAria {
    id: string;
    'aria-invalid': 'true' | undefined;
    'aria-describedby': string | undefined;
  }
</script>

<script lang="ts">
  // A labelled form field with its hint and its error. The control comes
  // from the caller and gets the id and the aria attributes that tie the
  // hint and the server's message to it:
  //
  //   <Field id="srv-host" label="Host" error={errors.host}>
  //     {#snippet children(a)}<input {...a} type="text" bind:value={form.host} />{/snippet}
  //   </Field>
  import type { Snippet } from 'svelte';

  let {
    id,
    label,
    error = null,
    hint = null,
    children,
  }: {
    id: string;
    label: string;
    error?: string | null;
    hint?: string | null;
    children: Snippet<[FieldAria]>;
  } = $props();

  const aria = $derived<FieldAria>({
    id,
    'aria-invalid': error ? 'true' : undefined,
    'aria-describedby': [hint ? `${id}-hint` : '', error ? `${id}-error` : ''].filter(Boolean).join(' ') || undefined,
  });
</script>

<div class="adm-field">
  <label for={id}>{label}</label>
  {@render children(aria)}
  {#if hint}<p class="adm-hint" id="{id}-hint">{hint}</p>{/if}
  {#if error}<p class="adm-field-error" id="{id}-error" role="alert" data-testid="{id}-error">{error}</p>{/if}
</div>
