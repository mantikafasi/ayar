<script lang="ts">
  import { onMount } from 'svelte'
  import { api, ApiError } from '../lib/api'
  import { onEvent, onReconnect } from '../lib/events'
  import { go } from '../lib/router.svelte'
  import { same, show, timeAgo, zero } from '../lib/format'
  import { ask, toast } from '../lib/ui.svelte'
  import type { AppDetail, Field as FieldT, ScopeView } from '../lib/types'
  import Field from '../components/Field.svelte'
  import Modal from '../components/Modal.svelte'
  import Icon from '../components/Icon.svelte'

  let { detail, sub, onreload }: { detail: AppDetail; sub?: string; onreload: () => void } = $props()

  const slug = $derived(detail.app.slug)
  const label = $derived(detail.schema?.scope?.label ?? 'Scope')
  const plural = $derived(detail.schema?.scope?.plural || label + 's')
  const canEdit = $derived(detail.access !== 'view')
  const base = $derived(`/apps/${encodeURIComponent(slug)}/scopes`)
  const enc = encodeURIComponent

  // Only the fields that can differ per scope.
  const sections = $derived(
    (detail.schema?.sections ?? [])
      .map((s) => ({ ...s, fields: s.fields.filter((f) => f.scoped || s.scoped) }))
      .filter((s) => s.fields.length > 0),
  )
  const scopedFields = $derived(sections.flatMap((s) => s.fields))

  // Global values, kept in step with live changes.
  let globals = $state<Record<string, unknown>>({})
  let globalSecrets = $state<string[]>([])
  $effect.pre(() => {
    globals = structuredClone($state.snapshot(detail.values))
    globalSecrets = [...detail.secrets_set]
  })

  // ---- the list ----
  let list = $state<ScopeView[] | null>(null)
  let error = $state('')
  let q = $state('')

  async function loadList() {
    try {
      list = await api<ScopeView[]>('GET', `/apps/${enc(slug)}/scopes`)
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }

  const shown = $derived.by(() => {
    const needle = q.trim().toLowerCase()
    return (list ?? [])
      .filter((s) => !needle || s.id.toLowerCase().includes(needle) || s.name.toLowerCase().includes(needle))
      .sort((a, b) => (a.name || a.id).localeCompare(b.name || b.id))
  })

  // ---- adding ----
  let adding = $state<{ id: string; name: string; error: string; busy: boolean } | null>(null)
  async function add() {
    const d = adding
    if (!d) return
    d.busy = true
    d.error = ''
    const id = d.id.trim()
    try {
      await api('POST', `/apps/${enc(slug)}/scopes`, { id, name: d.name.trim() })
      adding = null
      toast(`Added ${label.toLowerCase()} ${id}`)
      go(`${base}/${enc(id)}`)
    } catch (e: any) {
      d.error = e.message
      d.busy = false
    }
  }

  // ---- one scope's overrides ----
  let cur = $state<ScopeView | null>(null)
  let missing = $state(false)
  let on = $state<Record<string, boolean>>({})
  let form = $state<Record<string, any>>({})
  let cleared = $state<Record<string, boolean>>({})
  let errors = $state<Record<string, string>>({})
  let saving = $state(false)
  let formError = $state('')

  const had = (k: string) => !!cur && k in cur.values
  const fresh = (f: FieldT) => (f.type === 'secret' ? null : structuredClone($state.snapshot(globals[f.key] ?? zero(f))))

  function isDirty(f: FieldT): boolean {
    if (!!on[f.key] !== had(f.key)) return true
    if (!on[f.key]) return false
    if (f.type === 'secret') return form[f.key] != null && (form[f.key] !== '' || !!cleared[f.key])
    return !same(form[f.key], cur?.values[f.key])
  }
  const dirty = $derived(scopedFields.filter(isDirty))

  // Set up the editor from the server copy; keys being edited stay as they are.
  function sync(sv: ScopeView, keepDirty: boolean) {
    const keep = new Set(keepDirty ? dirty.map((f) => f.key) : [])
    cur = sv
    for (const f of scopedFields) {
      if (keep.has(f.key)) continue
      const has = f.key in sv.values
      on[f.key] = has
      form[f.key] = has && f.type !== 'secret' ? structuredClone(sv.values[f.key]) : fresh(f)
      cleared[f.key] = false
      delete errors[f.key]
    }
  }

  async function loadScope(keepDirty = false) {
    if (!sub) return
    try {
      sync(await api<ScopeView>('GET', `/apps/${enc(slug)}/scopes/${enc(sub)}`), keepDirty)
      missing = false
    } catch (e: any) {
      if (e.status === 404) missing = true
      else error = e.message
    }
  }

  // Open the scope named in the address.
  $effect(() => {
    const s = sub
    cur = null
    missing = false
    errors = {}
    formError = ''
    if (s) loadScope()
  })

  function override(f: FieldT) {
    on[f.key] = true
    if (!had(f.key)) form[f.key] = fresh(f)
  }

  async function save() {
    if (!cur || dirty.length === 0) return
    const values: Record<string, unknown> = {}
    for (const f of dirty) {
      if (!on[f.key]) values[f.key] = null
      else values[f.key] = f.type === 'secret' ? (form[f.key] ?? '') : $state.snapshot(form[f.key])
    }
    saving = true
    formError = ''
    errors = {}
    try {
      await api('PATCH', `/apps/${enc(slug)}/scopes/${enc(cur.id)}`, { values })
      toast(`Saved overrides for ${cur.name || cur.id}`)
      await loadScope()
    } catch (e) {
      if (e instanceof ApiError && Object.keys(e.errors).length) errors = e.errors
      else formError = (e as Error).message
    } finally {
      saving = false
    }
  }

  function discard() {
    if (cur) sync(cur, false)
    errors = {}
    formError = ''
  }

  async function rename() {
    if (!cur) return
    const name = await ask({
      title: `Rename ${cur.id}`,
      body: `Only the name shown here changes. The id the app uses stays ${cur.id}.`,
      confirm: 'Rename',
      input: { label: 'Name', value: cur.name },
    })
    if (name === null) return
    try {
      await api('PATCH', `/apps/${enc(slug)}/scopes/${enc(cur.id)}`, { name: name.trim() })
      toast('Renamed')
      loadScope(true)
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }

  async function remove() {
    if (!cur) return
    const n = cur.overrides
    const ok = await ask({
      title: `Delete ${label.toLowerCase()} ${cur.name || cur.id}?`,
      body: (n ? `Its ${n} override${n === 1 ? ' is' : 's are'} removed and connected instances go back to the global values. ` : '') +
        'If the app reports it again, it comes back with no overrides.',
      confirm: 'Delete',
      danger: true,
    })
    if (!ok) return
    try {
      await api('DELETE', `/apps/${enc(slug)}/scopes/${enc(cur.id)}`)
      toast(`Deleted ${cur.name || cur.id}`)
      go(base)
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }

  // show_if looks at the value this scope ends up with.
  const effective = (k: string) => (on[k] ? form[k] : globals[k])
  const visible = (f: FieldT) => !f.show_if || same(effective(f.show_if.key), f.show_if.equals)
  const inherited = (f: FieldT) =>
    f.type === 'secret' ? (globalSecrets.includes(f.key) ? 'set' : 'not set') : show(globals[f.key])

  onMount(() => {
    loadList()
    const offE = onEvent((e) => {
      if (e.app !== slug) return
      if (e.type === 'scopes') {
        loadList()
        if (sub) loadScope(true)
      }
      if (e.type === 'change') {
        let secret = false
        for (const it of e.data.items as { scope?: string; key: string; value: unknown }[]) {
          if (it.scope) continue
          if (globalSecrets.includes(it.key) || detail.schema?.sections.some((s) => s.fields.some((f) => f.key === it.key && f.type === 'secret'))) secret = true
          else globals[it.key] = it.value
        }
        if (secret) onreload()
      }
    })
    const offR = onReconnect(() => {
      loadList()
      if (sub) loadScope(true)
    })
    return () => {
      offE()
      offR()
    }
  })
</script>

{#if error}<p class="error">{error}</p>{/if}

{#if sub}
  <div class="crumb"><a href={'#' + base}>{plural}</a> /</div>
  {#if missing}
    <div class="card empty">
      <Icon name="layers" size={24} />
      <p>No {label.toLowerCase()} <span class="mono">{sub}</span>.</p>
      <a class="btn" href={'#' + base}>Back to the list</a>
    </div>
  {:else if !cur}
    <p class="muted">Loading…</p>
  {:else}
    <div class="page-head">
      <div>
        <h1>{cur.name || cur.id}</h1>
        <div class="sub"><span class="mono">{cur.id}</span> · {cur.overrides} override{cur.overrides === 1 ? '' : 's'}
          · {cur.seen_at ? `reported by the app ${timeAgo(cur.seen_at)}` : cur.added_by ? `added by ${cur.added_by}` : 'never reported by the app'}</div>
      </div>
      {#if canEdit}
        <div class="row">
          <button onclick={rename}><Icon name="edit" />Rename</button>
          <button class="danger" onclick={remove}><Icon name="trash" />Delete</button>
        </div>
      {/if}
    </div>
    {#if !canEdit}
      <div class="notice info"><Icon name="lock" /><span>View access: overrides are read only.</span></div>
    {/if}
    <form onsubmit={(e) => { e.preventDefault(); save() }}>
      {#each sections as s (s.id)}
        <div class="card">
          <div class="card-head"><h2>{s.label || s.id}</h2></div>
          {#each s.fields as f (f.key)}
            {#if visible(f)}
              <div class="ovr" class:set={on[f.key]}>
                {#if on[f.key]}
                  <Field field={f} bind:value={form[f.key]} bind:cleared={cleared[f.key]} error={errors[f.key]} disabled={!canEdit}
                    secretSet={!!cur.secrets_set.includes(f.key)} />
                  <div class="ovr-foot">
                    <span></span>
                    <div class="row">
                      <span class="badge accent">overridden</span>
                      <span class="faint grow">global: {inherited(f)}</span>
                      {#if canEdit}<button type="button" onclick={() => (on[f.key] = false)}><Icon name="undo" />Reset to global</button>{/if}
                    </div>
                  </div>
                {:else}
                  <div class="field">
                    <div class="label">
                      <span class="name">{f.label || f.key}
                        {#if had(f.key)}<span class="badge warn">resets to global on save</span>{/if}
                      </span>
                    </div>
                    <div class="control row nowrap">
                      <span class="grow inherit">Inherits global: <span class="mono">{inherited(f)}</span></span>
                      {#if canEdit && !f.readonly}
                        <button type="button" onclick={() => override(f)}><Icon name={had(f.key) ? 'undo' : 'edit'} />{had(f.key) ? 'Undo' : 'Override'}</button>
                      {/if}
                    </div>
                    {#if errors[f.key]}<div class="error">{errors[f.key]}</div>{/if}
                  </div>
                {/if}
              </div>
            {/if}
          {/each}
        </div>
      {/each}
      {#if canEdit}
        <div class="card sticky-foot">
          <div class="row">
            <button class="primary" disabled={dirty.length === 0 || saving}>{#if !saving}<Icon name="check" />{/if}{saving ? 'Saving…' : 'Save overrides'}</button>
            {#if dirty.length > 0}
              <button type="button" onclick={discard}>Discard</button>
              <span class="grow"></span>
              <span class="badge warn">{dirty.length} unsaved</span>
            {/if}
            {#if formError}<span class="error">{formError}</span>{/if}
          </div>
        </div>
      {/if}
    </form>
  {/if}
{:else}
  <div class="spread">
    <input class="maxw" type="search" bind:value={q} placeholder={`Search ${plural.toLowerCase()} by name or id`} aria-label={`Search ${plural.toLowerCase()}`} />
    {#if canEdit}<button class="primary" onclick={() => (adding = { id: '', name: '', error: '', busy: false })}><Icon name="plus" />Add {label.toLowerCase()}</button>{/if}
  </div>
  {#if detail.schema?.scope?.help}<p class="muted">{detail.schema.scope.help}</p>{/if}
  {#if list === null}
    <p class="muted">Loading…</p>
  {:else if list.length === 0}
    <div class="card empty">
      <Icon name="layers" size={24} />
      <p>No {plural.toLowerCase()} yet. The app reports them when it connects{canEdit ? `, or add one by its id` : ''}.</p>
    </div>
  {:else}
    <div class="card flush table-wrap">
      <table>
        <thead><tr><th>{label}</th><th>ID</th><th class="num">Overrides</th><th>Last seen</th><th></th></tr></thead>
        <tbody>
          {#each shown as s (s.id)}
            <tr>
              <td><a href={`#${base}/${enc(s.id)}`}><strong>{s.name || s.id}</strong></a></td>
              <td class="mono muted">{s.id}</td>
              <td class="num">{s.overrides || '—'}</td>
              <td class="muted">{s.seen_at ? timeAgo(s.seen_at) : s.added_by ? `added by ${s.added_by}` : 'never'}</td>
              <td class="end"><a class="btn" href={`#${base}/${enc(s.id)}`}>{canEdit ? 'Edit' : 'Open'}</a></td>
            </tr>
          {:else}
            <tr><td colspan="5" class="muted">Nothing matches “{q}”.</td></tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
{/if}

{#if adding}
  <Modal title={`Add a ${label.toLowerCase()}`} onclose={() => (adding = null)} onsubmit={add}>
    <p>The id the app uses for it. Overrides can be set before the app reports it.</p>
    <label class="stack"><span class="lbl">ID</span>
      <input class="mono" bind:value={adding.id} required maxlength="128" autocomplete="off" /></label>
    <label class="stack"><span class="lbl">Name (optional)</span>
      <input bind:value={adding.name} maxlength="200" autocomplete="off" /></label>
    {#if adding.error}<p class="error">{adding.error}</p>{/if}
    {#snippet actions()}
      <button type="button" onclick={() => (adding = null)}>Cancel</button>
      <button class="primary" disabled={adding?.busy || !adding?.id.trim()}>Add</button>
    {/snippet}
  </Modal>
{/if}
