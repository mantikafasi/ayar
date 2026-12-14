<script lang="ts">
  import { onMount } from 'svelte'
  import { api, ApiError } from '../lib/api'
  import { onEvent, onReconnect } from '../lib/events'
  import { timeAgo, dur, zero } from '../lib/format'
  import { atLeast } from '../lib/state.svelte'
  import { ask, toast } from '../lib/ui.svelte'
  import type { Action, AppDetail, Run, ScopeView } from '../lib/types'
  import Field from '../components/Field.svelte'
  import Modal from '../components/Modal.svelte'
  import Icon from '../components/Icon.svelte'

  let { detail }: { detail: AppDetail } = $props()

  const slug = $derived(detail.app.slug)
  const enc = encodeURIComponent
  const acts = $derived(detail.schema?.actions ?? [])
  const online = $derived(detail.instances.length > 0)
  const scopeLabel = $derived(detail.schema?.scope?.label ?? 'Scope')
  const allowed = (a: Action) => atLeast(detail.access, a.access ?? 'edit')
  const label = (a: Action) => a.label || a.id
  const why = (a: Action) =>
    !allowed(a) ? `You need ${a.access ?? 'edit'} access to run this` : !online ? 'No instance of this app is connected' : ''

  let runs = $state<Run[] | null>(null)
  let error = $state('')
  let scopes = $state<ScopeView[]>([])
  let expanded = $state<Record<number, boolean>>({})

  async function loadRuns() {
    try {
      runs = await api<Run[]>('GET', `/apps/${enc(slug)}/runs?limit=50`)
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }
  async function loadScopes() {
    scopes = await api<ScopeView[]>('GET', `/apps/${enc(slug)}/scopes`).catch(() => scopes)
  }
  const scopeName = (id?: string) => (id ? scopes.find((s) => s.id === id)?.name || id : '')

  function upsert(r: Run) {
    if (!runs) return
    const i = runs.findIndex((x) => x.id === r.id)
    if (i >= 0) runs[i] = r
    else runs.unshift(r)
  }

  // ---- pressing a button ----
  interface Pending {
    a: Action
    scope: string
    params: Record<string, any>
    cleared: Record<string, boolean>
    errors: Record<string, string>
    error: string
    busy: boolean
  }
  let pending = $state<Pending | null>(null)
  let busy = $state('')

  async function press(a: Action) {
    if (a.scoped || a.fields?.length) {
      if (a.scoped) loadScopes()
      pending = {
        a, scope: '', error: '', busy: false, errors: {},
        params: Object.fromEntries((a.fields ?? []).map((f) => [f.key, f.type === 'secret' ? null : zero(f)])),
        cleared: Object.fromEntries((a.fields ?? []).map((f) => [f.key, false])),
      }
      return
    }
    if (a.confirm || a.danger) {
      const ok = await ask({ title: `${label(a)}?`, body: a.confirm || 'This runs on the app right away.', confirm: label(a), danger: a.danger })
      if (!ok) return
    }
    busy = a.id
    try {
      await start(a, '', {})
    } catch (e: any) {
      toast(e.message, 'error')
    } finally {
      busy = ''
    }
  }

  async function start(a: Action, scope: string, params: Record<string, unknown>) {
    const body: Record<string, unknown> = { params }
    if (a.scoped) body.scope = scope
    const r = await api<Run>('POST', `/apps/${enc(slug)}/actions/${enc(a.id)}`, body)
    expanded[r.id] = true
    upsert(r)
    toast(`Started ${label(a)}`, 'info')
  }

  async function submit() {
    const p = pending
    if (!p) return
    p.busy = true
    p.error = ''
    p.errors = {}
    const params: Record<string, unknown> = {}
    for (const f of p.a.fields ?? []) {
      const v = $state.snapshot(p.params[f.key])
      if (v !== null && v !== undefined) params[f.key] = v
    }
    try {
      await start(p.a, p.scope.trim(), params)
      pending = null
    } catch (e) {
      if (e instanceof ApiError && Object.keys(e.errors).length) p.errors = e.errors
      else p.error = (e as Error).message
      p.busy = false
    }
  }

  const statusText: Record<Run['status'], string> = { running: 'running', ok: 'done', error: 'failed', timeout: 'timed out', offline: 'offline' }
  const statusClass: Record<Run['status'], string> = { running: 'accent', ok: 'on', error: 'err', timeout: 'warn', offline: '' }
  const hasParams = (r: Run) => r.params && Object.keys(r.params).length > 0

  onMount(() => {
    loadRuns()
    if (acts.some((a) => a.scoped)) loadScopes()
    const offE = onEvent((e) => {
      if (e.app !== slug) return
      if (e.type === 'action' && e.data?.id) upsert(e.data as Run)
      if (e.type === 'scopes' && scopes.length) loadScopes()
    })
    const offR = onReconnect(loadRuns)
    return () => {
      offE()
      offR()
    }
  })
</script>

{#if !online}
  <div class="notice"><Icon name="plug" /><span>No instance is connected, so actions can't run.</span></div>
{/if}

<div class="card">
  <div class="card-head"><h2>Actions</h2><span class="muted small">{acts.length}</span></div>
  {#each acts as a (a.id)}
    {@const reason = why(a)}
    <div class="action-row">
      <div class="grow">
        <div class="row">
          <strong>{label(a)}</strong>
          {#if a.scoped}<span class="badge">per {scopeLabel.toLowerCase()}</span>{/if}
          {#if a.target === 'all'}<span class="badge">all instances</span>{/if}
          {#if a.access === 'manage'}<span class="badge">manage access</span>{/if}
        </div>
        {#if a.help}<div class="help">{a.help}</div>{/if}
      </div>
      <span title={reason}>
        <button class={a.danger ? 'danger' : ''} disabled={!!reason || busy === a.id} onclick={() => press(a)}>
          <Icon name="play" />{a.fields?.length || a.scoped ? `${label(a)}…` : label(a)}
        </button>
      </span>
    </div>
  {/each}
</div>

<h3>Recent runs</h3>
{#if error}<p class="error">{error}</p>{/if}
{#if runs === null}
  <p class="muted">Loading…</p>
{:else if runs.length === 0}
  <div class="card empty"><Icon name="history" size={24} /><p>No runs yet.</p></div>
{:else}
  <div class="card flush">
    {#each runs as r (r.id)}
      <details class="run" open={!!expanded[r.id]} ontoggle={(e) => (expanded[r.id] = e.currentTarget.open)}>
        <summary>
          <span class="chev"><Icon name="chevron" /></span>
          <span class="badge {statusClass[r.status]}">{#if r.status === 'running'}<span class="spin"></span>{/if}{statusText[r.status]}</span>
          <span class="grow">
            <strong>{r.label || r.action}</strong>
            {#if r.scope}<span class="muted"> · {scopeLabel} {scopeName(r.scope)}</span>{/if}
            {#if r.message}<span class="muted run-msg"> — {r.message}</span>{/if}
          </span>
          <span class="muted small nowrap">{r.actor} · <span title={new Date(r.started_at * 1000).toLocaleString()}>{timeAgo(r.started_at)}</span>
            {#if r.finished_at} · {dur(Math.max(0, r.finished_at - r.started_at))}{/if}</span>
        </summary>
        <div class="run-body">
          {#if hasParams(r)}
            <div class="small muted">Inputs</div>
            <pre>{JSON.stringify(r.params, null, 2)}</pre>
          {/if}
          {#each r.results ?? [] as res (res.instance)}
            <div class="row small">
              <span class="dot" class:on={res.ok} class:bad={!res.ok}></span>
              <strong class="mono">{res.instance}</strong>
              <span class="muted">{res.ok ? 'ok' : 'failed'}{res.message ? ` — ${res.message}` : ''}</span>
            </div>
            {#if res.output}<pre class="out">{res.output}</pre>{/if}
          {:else}
            <p class="muted small">{r.status === 'running' ? 'Waiting for the app…' : 'No instance answered.'}</p>
          {/each}
        </div>
      </details>
    {/each}
  </div>
{/if}

{#if pending}
  {@const a = pending.a}
  <Modal title={label(a)} wide={!!a.fields?.length} onclose={() => (pending = null)} onsubmit={submit}>
    {#if a.help}<p>{a.help}</p>{/if}
    {#if a.confirm}<div class="notice">{a.confirm}</div>{/if}
    {#if a.scoped}
      <label class="stack"><span class="lbl">{scopeLabel}</span>
        <input class="mono" list="scope-pick" bind:value={pending.scope} required autocomplete="off"
          placeholder={`Pick or type a ${scopeLabel.toLowerCase()} id`} />
      </label>
      <datalist id="scope-pick">
        {#each scopes as s (s.id)}<option value={s.id}>{s.name}</option>{/each}
      </datalist>
      {#if pending.scope && scopes.find((s) => s.id === pending?.scope.trim())?.name}
        <div class="help">{scopes.find((s) => s.id === pending?.scope.trim())?.name}</div>
      {/if}
    {/if}
    {#each a.fields ?? [] as f (f.key)}
      <Field field={f} bind:value={pending.params[f.key]} bind:cleared={pending.cleared[f.key]} error={pending.errors[f.key]} />
    {/each}
    {#if pending.error}<p class="error">{pending.error}</p>{/if}
    {#snippet actions()}
      <button type="button" onclick={() => (pending = null)}>Cancel</button>
      <button class={a.danger ? 'danger' : 'primary'} disabled={pending?.busy || (a.scoped && !pending?.scope.trim())}>{label(a)}</button>
    {/snippet}
  </Modal>
{/if}
