<script lang="ts">
  // The admin start page: the account, the servers, the host's health and
  // the latest audit entries, each with a link to its page. A part whose
  // request fails says so and does not hold the others back.
  import { onMount } from 'svelte';
  import type { PageProps } from '../pages';
  import { session } from '../session.svelte';
  import { pairAudit, showTime, type AuditEntry, type Health, type Server } from '../manage';

  let { rest: _rest }: PageProps = $props();
  const me = $derived(session.me);

  let servers = $state.raw<Server[] | null>(null);
  let health = $state.raw<Health | null>(null);
  let audit = $state.raw<AuditEntry[] | null>(null);
  let failed = $state<Record<string, boolean>>({});

  onMount(() => {
    let alive = true;
    const load = async <T,>(key: string, path: string, set: (v: T) => void) => {
      try {
        const v = await session.api.get<T>(path);
        if (alive) set(v);
      } catch {
        if (alive) failed[key] = true;
      }
    };
    void load<{ servers: Server[] }>('servers', 'servers', (v) => (servers = v.servers));
    void load<Health>('health', 'health', (v) => (health = v));
    void load<{ entries: AuditEntry[] | null }>('audit', 'audit?limit=10', (v) => (audit = v.entries ?? []));
    return () => {
      alive = false;
    };
  });

  const measured = $derived(servers?.filter((s) => s.enabled).length ?? 0);
  const publicCount = $derived(servers?.filter((s) => s.public).length ?? 0);
  const backedOff = $derived(servers?.filter((s) => s.backoff_mult > 1 || s.state === 'refused').length ?? 0);
  const recent = $derived(pairAudit(audit ?? []).slice(0, 5));
  const KIND: Record<string, string> = { success: 'ok', failure: 'bad', requested: 'warn' };
</script>

<h1>Administration</h1>
<div class="adm-grid">
  <section class="adm-panel" aria-labelledby="ov-account">
    <h2 id="ov-account">Account</h2>
    {#if me}
      <dl class="adm-facts" data-testid="admin-overview">
        <dt>Signed in as</dt>
        <dd>{me.username}</dd>
        <dt>Two-factor authentication</dt>
        <dd data-testid="overview-totp">{me.totp_enabled ? 'On' : 'Off'}</dd>
      </dl>
      {#if !me.totp_enabled}
        <p class="adm-msg" data-kind="warn">
          This account signs in with a password alone. <a href="/admin/account">Set up two-factor authentication</a>.
        </p>
      {/if}
    {/if}
    <p class="ov-link"><a href="/admin/account">Account settings →</a></p>
  </section>

  <section class="adm-panel" aria-labelledby="ov-servers">
    <h2 id="ov-servers">Servers</h2>
    {#if servers}
      <dl class="adm-facts">
        <dt>servers</dt>
        <dd>{servers.length}</dd>
        <dt>measured</dt>
        <dd>{measured}</dd>
        <dt>public</dt>
        <dd>{publicCount}</dd>
        <dt>refused or backed off</dt>
        <dd>
          {#if backedOff > 0}<span class="adm-tag" data-kind="warn">{backedOff}</span>{:else}<span class="adm-tag" data-kind="ok">none</span>{/if}
        </dd>
      </dl>
    {:else if failed.servers}
      <p class="adm-muted">The server list could not be loaded.</p>
    {:else}
      <p class="adm-muted" role="status">Loading…</p>
    {/if}
    <p class="ov-link"><a href="/admin/servers">Manage servers →</a></p>
  </section>

  <section class="adm-panel" aria-labelledby="ov-health">
    <h2 id="ov-health">Health</h2>
    {#if health}
      <dl class="adm-facts">
        <dt>host clock</dt>
        <dd>
          {#if !health.host_clock.available}
            <span class="adm-tag">not readable</span>
          {:else if health.host_clock.synced}
            <span class="adm-tag" data-kind="ok">synchronised</span>
          {:else}
            <span class="adm-tag" data-kind="bad">not synchronised</span>
          {/if}
        </dd>
        <dt>network mode</dt>
        <dd>{health.network_mode || '—'}</dd>
        <dt>timestamps</dt>
        <dd>{health.timestamping.tx} / {health.timestamping.rx}</dd>
      </dl>
    {:else if failed.health}
      <p class="adm-muted">The health report could not be loaded.</p>
    {:else}
      <p class="adm-muted" role="status">Loading…</p>
    {/if}
    <p class="ov-link"><a href="/admin/health">Health details →</a></p>
  </section>

  <section class="adm-panel" aria-labelledby="ov-audit">
    <h2 id="ov-audit">Recent changes</h2>
    {#if audit}
      {#if recent.length === 0}
        <p class="adm-muted">Nothing recorded yet.</p>
      {:else}
        <ul class="ov-audit">
          {#each recent as r (r.entry.id)}
            <li>
              <span class="adm-tag" data-kind={KIND[r.entry.result]}>{r.entry.result}</span>
              <span class="ov-what">{r.entry.action}{r.entry.object ? ` · ${r.entry.object}` : ''}</span>
              <span class="adm-muted ov-when">{r.entry.actor_name || '—'} · {showTime(r.entry.time)} (local)</span>
            </li>
          {/each}
        </ul>
      {/if}
    {:else if failed.audit}
      <p class="adm-muted">The audit log could not be loaded.</p>
    {:else}
      <p class="adm-muted" role="status">Loading…</p>
    {/if}
    <p class="ov-link"><a href="/admin/audit">Full audit log →</a></p>
  </section>
</div>

<style>
  .adm-panel {
    display: flex;
    flex-direction: column;
  }
  .ov-link {
    margin: auto 0 0;
    padding-top: var(--sp-3);
    font-size: var(--fs-sm);
  }
  .ov-audit {
    margin: 0;
    padding: 0;
    list-style: none;
    font-size: var(--fs-sm);
  }
  .ov-audit li {
    display: flex;
    flex-wrap: wrap;
    align-items: baseline;
    gap: var(--sp-1) var(--sp-2);
    padding: var(--sp-2) 0;
    border-bottom: 1px solid var(--rule);
  }
  .ov-audit li:last-child {
    border-bottom: 0;
  }
  .ov-what {
    overflow-wrap: anywhere;
  }
  .ov-when {
    flex-basis: 100%;
    font-size: var(--fs-xs);
  }
</style>
