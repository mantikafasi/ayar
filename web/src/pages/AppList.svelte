<script lang="ts">
  import { timeAgo } from '../lib/format'
  import { apps, isAdmin } from '../lib/state.svelte'
  import Icon from '../components/Icon.svelte'

  // Recent: "5 min ago"; older: just the date.
  const since = (t: number) => (Date.now() / 1000 - t < 86400 ? timeAgo(t) : new Date(t * 1000).toLocaleDateString())
  const online = $derived((apps.list ?? []).filter((a) => a.online > 0).length)
</script>

<div class="page-head">
  <div>
    <h1>Apps</h1>
    {#if apps.list}<div class="sub">{apps.list.length} app{apps.list.length === 1 ? '' : 's'}, {online} online</div>{/if}
  </div>
  {#if isAdmin()}<a class="btn primary" href="#/new"><Icon name="plus" />New app</a>{/if}
</div>

{#if apps.error}<p class="error">{apps.error}</p>{/if}
{#if apps.list === null}
  <p class="muted">Loading…</p>
{:else if apps.list.length === 0}
  <div class="card empty">
    <Icon name="apps" size={24} />
    {#if isAdmin()}
      <p>No apps yet.</p>
      <a class="btn primary" href="#/new"><Icon name="plus" />New app</a>
    {:else}
      <p>No apps are shared with you.</p>
    {/if}
  </div>
{:else}
  <div class="app-grid">
    {#each apps.list as a (a.slug)}
      <a class="card app-card" href={'#/apps/' + encodeURIComponent(a.slug)}>
        <div class="top">
          <div class="grow">
            <div class="name">{a.name}</div>
            <span class="id"><span class="mono">{a.slug}</span>{#if a.access && a.access !== 'manage'}<span class="badge">{a.access} access</span>{/if}</span>
          </div>
          <span class="status" class:on={a.online > 0}><span class="dot" class:on={a.online > 0}></span>{a.online > 0 ? 'online' : 'offline'}</span>
        </div>
        <dl class="facts">
          <div><dt>Schema</dt><dd>{a.has_schema ? `rev ${a.rev}` : 'none yet'}</dd></div>
          <div><dt>Instances</dt><dd>{a.online}</dd></div>
          <div><dt>Created</dt><dd title={new Date(a.created_at * 1000).toLocaleString()}>{since(a.created_at)}</dd></div>
        </dl>
      </a>
    {/each}
  </div>
{/if}
