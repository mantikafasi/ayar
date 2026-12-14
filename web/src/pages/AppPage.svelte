<script lang="ts">
  import { onMount } from 'svelte'
  import { api } from '../lib/api'
  import { onEvent, onReconnect } from '../lib/events'
  import type { AppDetail } from '../lib/types'
  import SettingsTab from './SettingsTab.svelte'
  import StatsTab from './StatsTab.svelte'
  import HistoryTab from './HistoryTab.svelte'
  import ConnectionTab from './ConnectionTab.svelte'
  import SchemaTab from './SchemaTab.svelte'
  import ScopesTab from './ScopesTab.svelte'
  import ActionsTab from './ActionsTab.svelte'
  import AlertsTab from './AlertsTab.svelte'
  import Icon, { type IconName } from '../components/Icon.svelte'

  let { slug, tab, sub, publicUrl }: { slug: string; tab: string; sub?: string; publicUrl?: string } = $props()
  let detail = $state<AppDetail | null>(null)
  let error = $state('')
  let rejected = $state<string>('')

  async function load() {
    try {
      detail = await api<AppDetail>('GET', '/apps/' + encodeURIComponent(slug))
      error = ''
    } catch (e: any) {
      error = e.status === 404 ? 'No such app, or it is not shared with you.' : e.message
    }
  }

  onMount(() => {
    load()
    const offE = onEvent((e) => {
      if (e.app !== slug || !detail) return
      if (e.type === 'presence' || e.type === 'schema') load()
      if (e.type === 'change') detail.rev = e.data.rev
      if (e.type === 'rejected') {
        rejected = `${e.data.instance} could not apply rev ${e.data.rev}: ` +
          Object.entries(e.data.errors).map(([k, v]) => `${k} (${v})`).join(', ')
      }
    })
    const offR = onReconnect(load)
    return () => {
      offE()
      offR()
    }
  })

  const scopeDef = $derived(detail?.schema?.scope)
  const tabs = $derived(
    [
      ['settings', 'Settings', 'sliders', true],
      ['scopes', scopeDef ? scopeDef.plural || scopeDef.label + 's' : '', 'layers', !!scopeDef],
      ['actions', 'Actions', 'zap', !!detail?.schema?.actions?.length],
      ['stats', 'Stats', 'chart', true],
      ['alerts', 'Alerts', 'alert', true],
      ['history', 'History', 'history', true],
      ['connection', 'Connection', 'plug', detail?.access === 'manage'],
      ['schema', 'Schema', 'code', detail?.access === 'manage'],
    ].filter((t) => t[3]) as [string, string, IconName, boolean][],
  )
  const current = $derived(tabs.some((t) => t[0] === tab) ? tab : 'settings')
</script>

{#if error}
  <div class="card empty"><Icon name="apps" size={24} /><p>{error}</p><a class="btn" href="#/">Back to apps</a></div>
{:else if !detail}
  <p class="muted">Loading…</p>
{:else}
  <div class="crumb"><a href="#/">Apps</a> /</div>
  <div class="page-head">
    <div>
      <div class="title">
        <h1>{detail.app.name}</h1>
        {#if detail.access !== 'manage'}<span class="badge accent" title="Your access to this app">{detail.access} access</span>{/if}
      </div>
      <div class="sub"><span class="mono">{detail.app.slug}</span> · rev {detail.rev}</div>
    </div>
    <span class="status" class:on={detail.instances.length > 0}><span class="dot" class:on={detail.instances.length > 0}></span>{detail.instances.length > 1
      ? `${detail.instances.length} instances online` : detail.instances.length ? 'online' : 'offline'}</span>
  </div>

  <nav class="tabs">
    {#each tabs as [id, label, icon]}
      <a href={`#/apps/${encodeURIComponent(slug)}/${id}`} class:active={current === id}><Icon name={icon} />{label}</a>
    {/each}
  </nav>

  {#if rejected}
    <div class="notice row"><Icon name="alert" /><span class="grow">{rejected}</span><button onclick={() => (rejected = '')}>Dismiss</button></div>
  {/if}
  {#if current === 'scopes'}
    <ScopesTab {detail} {sub} onreload={load} />
  {:else if current === 'actions'}
    <ActionsTab {detail} />
  {:else if current === 'alerts'}
    <AlertsTab {detail} />
  {:else if current === 'stats'}
    <StatsTab {detail} />
  {:else if current === 'history'}
    <HistoryTab {slug} canEdit={detail.access !== 'view'} scopeLabel={scopeDef?.label} />
  {:else if current === 'connection'}
    <ConnectionTab {detail} {publicUrl} />
  {:else if current === 'schema'}
    <SchemaTab {detail} onchange={load} />
  {:else}
    <SettingsTab {detail} onreload={load} />
  {/if}
{/if}
