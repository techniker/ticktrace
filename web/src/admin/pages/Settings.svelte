<script lang="ts">
  // Comparison mode and the public dashboard's settings. The server
  // validates; its message is shown at the setting it names.
  import { ApiError } from '../client';
  import Field from '../Field.svelte';
  import { FACES, dashboardErrorKey, facesValue, type DashboardSettings } from '../manage';
  import type { PageProps } from '../pages';
  import { errorText, session } from '../session.svelte';

  let { rest: _rest }: PageProps = $props();

  let mode = $state<string | null>(null);
  let modeNote = $state<string | null>(null);
  let modeError = $state<string | null>(null);

  let dash = $state<DashboardSettings | null>(null);
  let values = $state<Record<string, string>>({});
  let faces = $state<Record<string, boolean>>({});
  let errors = $state<Record<string, string>>({});
  let dashNote = $state<string | null>(null);
  let dashError = $state<string | null>(null);
  let loadError = $state<string | null>(null);
  let busy = $state(false);

  const quiet = (e: unknown) => e instanceof ApiError && e.kind === 'unauthorized';

  function take(d: DashboardSettings) {
    dash = d;
    values = { ...d.values };
    const on = (d.values.faces_enabled ?? '').split(',');
    faces = Object.fromEntries(FACES.map((f) => [f, on.includes(f)]));
  }

  async function load() {
    loadError = null;
    try {
      const [c, d] = await Promise.all([
        session.api.get<{ mode: string }>('comparison'),
        session.api.get<DashboardSettings>('dashboard'),
      ]);
      mode = c.mode;
      take(d);
    } catch (e) {
      if (!quiet(e)) loadError = errorText(e);
    }
  }
  $effect(() => void load());

  async function saveMode(e: SubmitEvent) {
    e.preventDefault();
    if (busy || mode === null) return;
    busy = true;
    modeNote = modeError = null;
    try {
      mode = (await session.api.request<{ mode: string }>('PUT', 'comparison', { mode })).mode;
      modeNote = 'Comparison mode saved.';
    } catch (err) {
      if (!quiet(err)) modeError = errorText(err);
    } finally {
      busy = false;
    }
  }

  // The default face must be one of the enabled faces: only those are offered.
  const enabledFaces = $derived(FACES.filter((f) => faces[f]));

  async function saveDashboard(e: SubmitEvent) {
    e.preventDefault();
    if (busy || !dash) return;
    busy = true;
    dashNote = dashError = null;
    errors = {};
    try {
      const sent = { ...values, faces_enabled: facesValue(FACES, faces) };
      take(await session.api.request<DashboardSettings>('PUT', 'dashboard', { values: sent }));
      dashNote = 'Dashboard settings saved.';
    } catch (err) {
      const msg = err instanceof ApiError && err.kind === 'validation' ? (err.fields?.dashboard ?? null) : null;
      const key = msg ? dashboardErrorKey(msg, dash.keys) : null;
      if (msg && key) errors = { [key]: msg };
      else if (!quiet(err)) dashError = msg ?? errorText(err);
    } finally {
      busy = false;
    }
  }

  const LABELS: Record<string, { label: string; hint?: string }> = {
    site_title: { label: 'Site title', hint: 'Shown in the header and the browser tab. 1 to 80 characters.' },
    faces_enabled: { label: 'Clock faces offered' },
    default_face: { label: 'Default clock face', hint: 'Must be one of the faces offered.' },
    analog_mode: { label: 'Analog second hand' },
    led_color: { label: 'LED colour' },
    beep_short_hz: { label: 'Short beep pitch (Hz)', hint: '100 to 10000.' },
    beep_short_ms: { label: 'Short beep length (ms)', hint: '10 to 5000.' },
    beep_long_hz: { label: 'Long beep pitch (Hz)', hint: '100 to 10000.' },
    beep_long_ms: { label: 'Long beep length (ms)', hint: '10 to 5000.' },
    display_tz: { label: 'Display timezone', hint: 'An IANA name such as Europe/Berlin. Empty: each visitor’s own timezone.' },
    show_alarms_public: {
      label: 'Device alarms',
      hint: 'The pending alarms of Meinberg devices on the server cards. When off, the public API does not serve them.',
    },
  };
  const CHOICES: Record<string, string[]> = { analog_mode: ['sweep', 'step'], led_color: ['red', 'amber', 'green'] };
  const hintOf = (k: string, d: DashboardSettings) =>
    [LABELS[k]?.hint, d.defaults[k] ? `Default: ${d.defaults[k]}.` : ''].filter(Boolean).join(' ') || null;

  // The dashboard settings in groups: site, clock faces, beep.
  const FACE_KEYS = ['faces_enabled', 'default_face', 'analog_mode', 'led_color'];
  const GROUPS: { title: string; beep?: boolean; match: (k: string) => boolean }[] = [
    { title: 'Site', match: (k) => !k.startsWith('beep_') && !FACE_KEYS.includes(k) },
    { title: 'Clock faces', match: (k) => FACE_KEYS.includes(k) },
    { title: 'Beep', beep: true, match: (k) => k.startsWith('beep_') },
  ];
</script>

<h1>Settings</h1>
{#if loadError}<p class="adm-msg" data-kind="error" role="alert">{loadError}</p>{/if}

{#if mode !== null}
  <section class="adm-panel" aria-labelledby="set-h-mode">
    <h2 id="set-h-mode">Comparison</h2>
    <p class="adm-muted">What each server's Δ is measured against.</p>
    {#if modeNote}<p class="adm-msg" data-kind="ok" role="status" data-testid="comparison-note">{modeNote}</p>{/if}
    {#if modeError}<p class="adm-msg" data-kind="error" role="alert">{modeError}</p>{/if}
    <form class="adm-form" method="post" onsubmit={saveMode} data-testid="comparison-form">
      <fieldset class="adm-group">
        <legend>Mode</legend>
        <label class="adm-check"><input type="radio" name="mode" value="reference" bind:group={mode} /> Reference: against the server marked as reference</label>
        <label class="adm-check"><input type="radio" name="mode" value="ensemble" bind:group={mode} /> Ensemble: against the median of the other servers</label>
      </fieldset>
      <div class="adm-actions"><button class="adm-btn" type="submit" disabled={busy}>Save comparison mode</button></div>
    </form>
  </section>
{/if}

{#if dash}
  <section class="adm-panel" aria-labelledby="set-h-dash">
    <h2 id="set-h-dash">Public dashboard</h2>
    {#if dashNote}<p class="adm-msg" data-kind="ok" role="status" data-testid="dashboard-note">{dashNote}</p>{/if}
    {#if dashError}<p class="adm-msg" data-kind="error" role="alert" data-testid="dashboard-error">{dashError}</p>{/if}
    <form class="adm-form" data-wide="full" method="post" onsubmit={saveDashboard} data-testid="dashboard-form" novalidate>
      {#snippet field(k: string)}
        {#if k === 'faces_enabled'}
          <fieldset class="adm-group" aria-describedby={errors[k] ? 'dash-faces-error' : undefined}>
            <legend>{LABELS[k].label}</legend>
            <div class="adm-checks">
              {#each FACES as f (f)}
                <label class="adm-check"><input
                type="checkbox"
                aria-describedby={errors[k] ? 'dash-alarms-hint dash-alarms-error' : 'dash-alarms-hint'}
                bind:checked={faces[f]} data-testid="dash-face-{f}" /> {f}</label>
              {/each}
            </div>
            {#if errors[k]}<p class="adm-field-error" id="dash-faces-error" role="alert" data-testid="dash-faces_enabled-error">{errors[k]}</p>{/if}
          </fieldset>
        {:else if k === 'show_alarms_public'}
          <fieldset class="adm-group">
            <legend>{LABELS[k].label}</legend>
            <label class="adm-check">
              <input
                type="checkbox"
                aria-describedby={errors[k] ? 'dash-alarms-hint dash-alarms-error' : 'dash-alarms-hint'}
                bind:checked={() => values[k] === 'true', (on) => (values[k] = on ? 'true' : 'false')}
                data-testid="dash-show_alarms_public"
              />
              Show device alarms on the public dashboard
            </label>
            <p class="adm-hint" id="dash-alarms-hint">{LABELS[k].hint}</p>
            {#if errors[k]}<p class="adm-field-error" id="dash-alarms-error" role="alert" data-testid="dash-show_alarms_public-error">{errors[k]}</p>{/if}
          </fieldset>
        {:else}
          <Field id="dash-{k}" label={LABELS[k]?.label ?? k} error={errors[k]} hint={dash ? hintOf(k, dash) : undefined}>
            {#snippet children(a)}
              {#if k === 'default_face'}
                <select {...a} bind:value={values[k]}>
                  {#each FACES as f (f)}<option value={f} disabled={!enabledFaces.includes(f)}>{f}{enabledFaces.includes(f) ? '' : ' (not offered)'}</option>{/each}
                </select>
              {:else if CHOICES[k]}
                <select {...a} bind:value={values[k]}>
                  {#each CHOICES[k] as c (c)}<option value={c}>{c}</option>{/each}
                </select>
              {:else}
                <input {...a} type="text" autocomplete="off" inputmode={k.startsWith('beep_') ? 'numeric' : undefined} bind:value={values[k]} />
              {/if}
            {/snippet}
          </Field>
        {/if}
      {/snippet}
      <div class="set-groups">
        {#each GROUPS as g (g.title)}
          {@const ks = dash.keys.filter(g.match)}
          {#if ks.length > 0}
            <fieldset class="set-group" class:beep={g.beep}>
              <legend>{g.title}</legend>
              <div class="set-fields">
                {#each ks as k (k)}{@render field(k)}{/each}
              </div>
            </fieldset>
          {/if}
        {/each}
      </div>
      <div class="adm-actions set-save"><button class="adm-btn" type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save dashboard settings'}</button></div>
    </form>
  </section>
{/if}

<style>
  .set-groups {
    display: grid;
    grid-template-columns: minmax(0, 1fr);
    gap: var(--sp-4);
  }
  @media (min-width: 1100px) {
    .set-groups {
      grid-template-columns: repeat(2, minmax(0, 1fr));
    }
  }
  .set-group {
    margin: 0;
    padding: var(--sp-4);
    border: 1px solid var(--rule);
    border-radius: var(--radius-sm);
    min-width: 0;
  }
  .set-group > legend {
    padding: 0 var(--sp-2);
    font-weight: 600;
  }
  .set-fields {
    display: grid;
    gap: var(--sp-4);
  }
  .beep .set-fields {
    grid-template-columns: repeat(auto-fit, minmax(min(100%, 12rem), 1fr));
  }
  .set-save {
    padding-top: var(--sp-3);
    border-top: 1px solid var(--rule);
  }
</style>
