<script lang="ts">
  import { onMount } from 'svelte'
  import { api } from '../lib/api'
  import { onEvent, onReconnect } from '../lib/events'
  import { dur, timeAgo, unix } from '../lib/format'
  import { fmtNum } from '../lib/num'
  import { isAdmin } from '../lib/state.svelte'
  import { ask, toast } from '../lib/ui.svelte'
  import type { AlertAgg, AlertEvent, AlertOp, AlertRule, AppDetail, MetricsInfo } from '../lib/types'
  import Modal from '../components/Modal.svelte'
  import Icon from '../components/Icon.svelte'

  let { detail }: { detail: AppDetail } = $props()

  const slug = $derived(detail.app.slug)
  const base = $derived(`/apps/${encodeURIComponent(slug)}/alerts`)
  const canManage = $derived(detail.access === 'manage')

  let rules = $state<AlertRule[] | null>(null)
  let events = $state<AlertEvent[]>([])
  let channels = $state<{ id: number; name: string; kind: string }[]>([])
  let metrics = $state<string[]>([])
  let error = $state('')

  async function loadRules() {
    try {
      rules = await api<AlertRule[]>('GET', base)
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }
  async function loadEvents() {
    events = await api<AlertEvent[]>('GET', `${base}/events?limit=50`).catch(() => events)
  }
  async function loadChannels() {
    channels = await api<typeof channels>('GET', '/channels').catch(() => channels)
  }
  async function loadMetrics() {
    const info = await api<MetricsInfo>('GET', `/apps/${encodeURIComponent(slug)}/metrics`).catch(() => null)
    if (info) metrics = info.series.map((s) => s.name).sort()
  }
  const reload = () => {
    loadRules()
    loadEvents()
  }

  const chanName = (id: number) => channels.find((c) => c.id === id)?.name ?? `#${id}`
  function condition(r: AlertRule): string {
    if (r.kind === 'offline') return `no instance connected for ${dur(r.for_secs || 120)}`
    return `${r.agg} of ${r.metric} ${r.op} ${fmtNum(r.threshold)} over ${dur(Math.max(r.for_secs, 60))}`
  }

  // ---- editing ----
  interface Draft {
    id: number
    name: string
    kind: 'metric' | 'offline'
    metric: string
    agg: AlertAgg
    op: AlertOp
    threshold: number
    forN: number
    forUnit: number
    channels: number[]
    enabled: boolean
    error: string
    busy: boolean
  }
  let draft = $state<Draft | null>(null)

  function splitDur(secs: number): [number, number] {
    if (secs >= 3600 && secs % 3600 === 0) return [secs / 3600, 3600]
    if (secs >= 60 && secs % 60 === 0) return [secs / 60, 60]
    return [secs, 1]
  }

  function edit(r?: AlertRule) {
    loadMetrics()
    loadChannels()
    const [forN, forUnit] = splitDur(r?.for_secs ?? 300)
    draft = {
      id: r?.id ?? 0, name: r?.name ?? '', kind: r?.kind ?? 'metric', metric: r?.metric ?? '', agg: r?.agg ?? 'avg',
      op: r?.op ?? '>', threshold: r?.threshold ?? 0, forN, forUnit, channels: [...(r?.channels ?? [])],
      enabled: r?.enabled ?? true, error: '', busy: false,
    }
  }

  function setKind(k: Draft['kind']) {
    if (!draft || draft.kind === k) return
    draft.kind = k
    if (!draft.id) [draft.forN, draft.forUnit] = k === 'offline' ? [2, 60] : [5, 60]
  }

  function toggleChannel(id: number) {
    if (!draft) return
    draft.channels = draft.channels.includes(id) ? draft.channels.filter((x) => x !== id) : [...draft.channels, id]
  }

  async function save() {
    const d = draft
    if (!d) return
    d.busy = true
    d.error = ''
    const body: Record<string, unknown> = {
      name: d.name.trim(), kind: d.kind, for_secs: Math.round(Number(d.forN) * d.forUnit), channels: d.channels, enabled: d.enabled,
    }
    if (d.kind === 'metric') Object.assign(body, { metric: d.metric.trim(), agg: d.agg, op: d.op, threshold: Number(d.threshold) })
    try {
      if (d.id) await api('PATCH', `${base}/${d.id}`, body)
      else await api('POST', base, body)
      toast(d.id ? `Saved ${body.name}` : `Added ${body.name}`)
      draft = null
      reload()
    } catch (e: any) {
      d.error = e.message
      d.busy = false
    }
  }

  async function setEnabled(r: AlertRule, enabled: boolean) {
    try {
      await api('PATCH', `${base}/${r.id}`, { enabled })
      r.enabled = enabled
      toast(`${r.name} ${enabled ? 'turned on' : 'turned off'}`)
      loadRules()
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }

  async function remove(r: AlertRule) {
    const ok = await ask({ title: `Delete ${r.name}?`, body: 'Its past events stay in the list below.', confirm: 'Delete', danger: true })
    if (!ok) return
    try {
      await api('DELETE', `${base}/${r.id}`)
      toast(`Deleted ${r.name}`)
      reload()
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }

  const metricChoices = $derived(draft && draft.metric && !metrics.includes(draft.metric) ? [draft.metric, ...metrics] : metrics)
  const canSave = $derived(!!draft && !!draft.name.trim() && Number(draft.forN) >= 0 && (draft.kind === 'offline' || !!draft.metric.trim()))

  onMount(() => {
    reload()
    loadChannels()
    let pending = false
    const offE = onEvent((e) => {
      if (e.app !== slug || e.type !== 'alerts' || pending) return
      pending = true
      setTimeout(() => {
        pending = false
        reload()
      }, 150)
    })
    const offR = onReconnect(reload)
    return () => {
      offE()
      offR()
    }
  })
</script>

{#if canManage}
  <div class="spread"><span class="grow"></span><button class="primary" onclick={() => edit()}><Icon name="plus" />New rule</button></div>
{:else}
  <div class="notice info"><Icon name="lock" /><span>Read only: changing alerts needs manage access.</span></div>
{/if}
{#if error}<p class="error">{error}</p>{/if}

{#if rules === null}
  <p class="muted">Loading…</p>
{:else if rules.length === 0}
  <div class="card empty"><Icon name="alert" size={24} /><p>No alert rules. A rule fires when a stat crosses a value or the app goes offline.</p></div>
{:else}
  <div class="card flush table-wrap">
    <table>
      <thead><tr><th>Rule</th><th>State</th><th>Last value</th><th>Sends to</th>{#if canManage}<th class="end">On</th><th></th>{/if}</tr></thead>
      <tbody>
        {#each rules as r (r.id)}
          <tr>
            <td><strong>{r.name}</strong><div class="sub">{condition(r)}</div></td>
            <td>
              {#if !r.enabled}<span class="badge">off</span>
              {:else if r.state === 'firing'}<span class="badge err" title={`since ${new Date(unix(r.state_since) * 1000).toLocaleString()}`}>firing</span>
                <div class="sub">{timeAgo(unix(r.state_since))}</div>
              {:else}<span class="badge on">ok</span>{/if}
            </td>
            <td>{#if r.kind === 'offline'}<span class="muted">—</span>{:else if r.last_value === null || r.last_value === undefined}<span class="faint" title="No samples in the window">no data</span>{:else}{fmtNum(r.last_value)}{/if}
              {#if r.last_eval}<div class="sub">checked {timeAgo(unix(r.last_eval))}</div>{/if}</td>
            <td>{#if r.channels.length}{r.channels.map(chanName).join(', ')}{:else}<span class="faint">this page only</span>{/if}</td>
            {#if canManage}
              <td class="end"><input type="checkbox" class="switch" role="switch" aria-label={`${r.name} on`} title={r.enabled ? 'Turn off' : 'Turn on'} checked={r.enabled}
                onchange={(e) => setEnabled(r, e.currentTarget.checked)} /></td>
              <td class="end">
                <button onclick={() => edit(r)}><Icon name="edit" />Edit</button>
                <button class="danger" onclick={() => remove(r)} aria-label={`Delete ${r.name}`}><Icon name="trash" />Delete</button>
              </td>
            {/if}
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

<h3>Recent events</h3>
{#if events.length === 0}
  <div class="card empty"><Icon name="inbox" size={24} /><p>None yet.</p></div>
{:else}
  <div class="card flush table-wrap">
    <table>
      <thead><tr><th>When</th><th>Rule</th><th>State</th><th class="num">Value</th><th>Message</th><th>Sent</th></tr></thead>
      <tbody>
        {#each events as ev (ev.id)}
          <tr>
            <td class="nowrap" title={new Date(unix(ev.at) * 1000).toLocaleString()}>{timeAgo(unix(ev.at))}</td>
            <td><strong>{ev.rule_name}</strong></td>
            <td><span class="badge {ev.state === 'firing' ? 'err' : 'on'}">{ev.state === 'firing' ? 'fired' : 'resolved'}</span></td>
            <td class="num">{ev.value === null || ev.value === undefined ? '—' : fmtNum(ev.value)}</td>
            <td class="muted">{ev.message}</td>
            <td>{#if ev.sent}<span class="ok-text" title="Every channel got it">yes</span>{:else}<span class="faint" title="At least one channel failed or none was set">no</span>{/if}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

{#if draft}
  <Modal title={draft.id ? `Edit ${draft.name || 'rule'}` : 'New alert rule'} wide onclose={() => (draft = null)} onsubmit={save}>
    <label class="stack"><span class="lbl">Name</span>
      <input bind:value={draft.name} required maxlength="100" placeholder="High CPU" autocomplete="off" /></label>
    <div class="stack">
      <span class="lbl">Fires when</span>
      <div class="segmented" role="radiogroup" aria-label="Kind">
        <button type="button" role="radio" aria-checked={draft.kind === 'metric'} class:on={draft.kind === 'metric'} onclick={() => setKind('metric')}>A stat crosses a value</button>
        <button type="button" role="radio" aria-checked={draft.kind === 'offline'} class:on={draft.kind === 'offline'} onclick={() => setKind('offline')}>The app is offline</button>
      </div>
    </div>
    {#if draft.kind === 'metric'}
      <div class="stack-row">
        <label class="stack"><span class="lbl">Of</span>
          <select bind:value={draft.agg}>{#each ['avg', 'max', 'min', 'sum', 'last'] as g}<option value={g}>{g}</option>{/each}</select></label>
        <label class="stack grow"><span class="lbl">Stat</span>
          {#if metricChoices.length}
            <select bind:value={draft.metric} required>
              <option value="" disabled>Pick a stat</option>
              {#each metricChoices as m}<option value={m}>{m}</option>{/each}
            </select>
          {:else}
            <input class="mono" bind:value={draft.metric} required placeholder="cpu.percent" />
          {/if}
        </label>
        <label class="stack"><span class="lbl">Is</span>
          <select bind:value={draft.op}>{#each ['>', '>=', '<', '<=', '=='] as o}<option value={o}>{o}</option>{/each}</select></label>
        <label class="stack"><span class="lbl">Value</span><input type="number" step="any" bind:value={draft.threshold} required /></label>
      </div>
      {#if metrics.length === 0}<p class="help">No stats reported yet; type the name the app will use.</p>{/if}
    {/if}
    <div class="stack">
      <span class="lbl">{draft.kind === 'offline' ? 'For at least' : 'Over the last'}</span>
      <div class="row nowrap">
        <input type="number" min="0" step="1" bind:value={draft.forN} class="w-num" aria-label="Duration" />
        <select bind:value={draft.forUnit} class="w-unit" aria-label="Unit">
          <option value={1}>seconds</option><option value={60}>minutes</option><option value={3600}>hours</option>
        </select>
      </div>
      {#if draft.kind === 'metric'}<p class="help">Values are combined over this window (at least a minute). No samples, no alert.</p>{/if}
    </div>
    <div class="stack">
      <span class="lbl">Send to</span>
      {#if channels.length}
        <div class="checks">
          {#each channels as c (c.id)}
            {@const on = draft.channels.includes(c.id)}
            <button type="button" class="opt" class:on aria-pressed={on} onclick={() => toggleChannel(c.id)}>{c.name} <span class="faint">{c.kind}</span></button>
          {/each}
        </div>
      {:else}
        <p class="help">No channels.
          {#if isAdmin()}Add one under <a href="#/notifications">Notifications</a>.{:else}An admin can add them.{/if}
          Without one, the rule only shows here.</p>
      {/if}
    </div>
    <label class="stack inline"><input type="checkbox" class="switch" role="switch" bind:checked={draft.enabled} /> On</label>
    {#if draft.error}<p class="error">{draft.error}</p>{/if}
    {#snippet actions()}
      <button type="button" onclick={() => (draft = null)}>Cancel</button>
      <button class="primary" disabled={draft?.busy || !canSave}>{draft?.id ? 'Save rule' : 'Add rule'}</button>
    {/snippet}
  </Modal>
{/if}
