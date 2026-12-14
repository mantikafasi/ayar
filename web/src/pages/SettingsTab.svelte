<script lang="ts">
  import { onMount } from 'svelte'
  import { api, ApiError } from '../lib/api'
  import { onEvent } from '../lib/events'
  import { same } from '../lib/format'
  import type { AppDetail, Field as FieldT, Section } from '../lib/types'
  import Field from '../components/Field.svelte'
  import Icon from '../components/Icon.svelte'
  import { toast } from '../lib/ui.svelte'

  let { detail, onreload }: { detail: AppDetail; onreload: () => void } = $props()

  const secretKeys = $derived(
    new Set((detail.schema?.sections ?? []).flatMap((s) => s.fields.filter((f) => f.type === 'secret').map((f) => f.key))),
  )

  // original: last known server values; form: what the user is editing.
  let original = $state<Record<string, any>>({})
  let form = $state<Record<string, any>>({})
  let cleared = $state<Record<string, boolean>>({})
  let errors = $state<Record<string, string>>({})
  let remote = $state<Record<string, boolean>>({})
  let saving = $state<string>('')
  let saved = $state<string>('')
  let sectionError = $state<Record<string, string>>({})
  let open = $state<Record<string, boolean>>({})

  const canEdit = $derived(detail.access !== 'view')
  const scope = $derived(detail.schema?.scope)
  const visible = (f: FieldT) => !f.show_if || same(form[f.show_if.key], f.show_if.equals)
  const isOpen = (s: Section) => open[s.id] ?? !s.collapsed

  function reset() {
    const v = $state.snapshot(detail.values)
    original = structuredClone(v)
    form = structuredClone(v)
    // Every key needs a defined entry: Field's `cleared` prop has a fallback,
    // and Svelte refuses bind:cleared={undefined} on such a prop.
    cleared = Object.fromEntries((detail.schema?.sections ?? []).flatMap((s) => s.fields.map((f) => [f.key, false])))
    remote = {}
  }
  // Reset the form whenever fresh detail arrives (initial load, schema change, reconnect).
  $effect.pre(() => {
    detail.values
    reset()
  })

  function isDirty(f: FieldT): boolean {
    if (f.type === 'secret') return form[f.key] != null && (form[f.key] !== '' || !!cleared[f.key])
    return !same(form[f.key], original[f.key])
  }
  const dirtyIn = (s: Section) => s.fields.filter(isDirty)

  onMount(() =>
    onEvent((e) => {
      if (e.app !== detail.app.slug || e.type !== 'change') return
      let secretChanged = false
      for (const it of e.data.items as { scope?: string; key: string; value: unknown }[]) {
        if (it.scope) continue // an override: the global form doesn't change
        if (secretKeys.has(it.key)) {
          secretChanged = true
          continue
        }
        const field = detail.schema?.sections.flatMap((s) => s.fields).find((f) => f.key === it.key)
        const dirty = field ? isDirty(field) : false
        original[it.key] = it.value
        if (!dirty) form[it.key] = structuredClone(it.value)
        else if (!same(form[it.key], it.value)) remote[it.key] = true
      }
      if (secretChanged) onreload()
    }),
  )

  async function save(s: Section) {
    const changed = dirtyIn(s)
    if (changed.length === 0) return
    const values: Record<string, unknown> = {}
    for (const f of changed) values[f.key] = $state.snapshot(form[f.key])
    saving = s.id
    sectionError[s.id] = ''
    for (const f of s.fields) delete errors[f.key]
    try {
      await api('PATCH', `/apps/${encodeURIComponent(detail.app.slug)}/values`, { values })
      for (const f of changed) {
        delete remote[f.key]
        if (f.type === 'secret') {
          form[f.key] = null
          cleared[f.key] = false
        } else {
          original[f.key] = structuredClone(values[f.key])
        }
      }
      if (changed.some((f) => f.type === 'secret')) onreload()
      saved = s.id
      setTimeout(() => saved === s.id && (saved = ''), 2500)
      toast(`Saved ${s.label || s.id}`)
    } catch (e) {
      if (e instanceof ApiError && Object.keys(e.errors).length) errors = { ...errors, ...e.errors }
      else sectionError[s.id] = (e as Error).message
    } finally {
      saving = ''
    }
  }

  function discard(s: Section) {
    for (const f of s.fields) {
      form[f.key] = f.type === 'secret' ? null : structuredClone($state.snapshot(original[f.key]))
      cleared[f.key] = false
      delete errors[f.key]
      delete remote[f.key]
    }
  }
</script>

{#if !detail.schema}
  <div class="card empty">
    <Icon name="code" size={24} />
    <p>No schema yet. The app sends one when it connects, or it can be pasted on the Schema tab.</p>
  </div>
{:else}
  {#if !canEdit}
    <div class="notice info"><Icon name="lock" /><span>View access: settings are read only.</span></div>
  {/if}
  {#each detail.schema.sections as s (s.id)}
    {@const dirty = dirtyIn(s)}
    {@const shown = isOpen(s)}
    <form class="card" onsubmit={(e) => { e.preventDefault(); save(s) }}>
      <div class="card-head">
        <button type="button" class="section-toggle" class:closed={!shown} aria-expanded={shown} onclick={() => (open[s.id] = !shown)}>
          <span class="chev"><Icon name="chevron" /></span>
          <h2>{s.label || s.id}</h2>
        </button>
        <div class="row">
          {#if dirty.length > 0 && !shown}<span class="badge warn">{dirty.length} unsaved</span>{/if}
          {#if scope && s.fields.some((f) => f.scoped || s.scoped)}
            <a class="badge accent" href={`#/apps/${encodeURIComponent(detail.app.slug)}/scopes`}
              title={`These are the global values. Each ${scope.label.toLowerCase()} can override them.`}><Icon name="layers" size={12} />can differ per {scope.label.toLowerCase()}</a>
          {/if}
        </div>
      </div>
      {#if shown}
        {#if s.description}<p class="intro">{s.description}</p>{/if}
        {#each s.fields as f (f.key)}
          {#if visible(f)}
            <Field field={f} bind:value={form[f.key]} bind:cleared={cleared[f.key]} error={errors[f.key]} disabled={!canEdit}
              secretSet={detail.secrets_set.includes(f.key)} remoteChanged={!!remote[f.key]} />
          {/if}
        {/each}
        {#if sectionError[s.id]}<p class="error">{sectionError[s.id]}</p>{/if}
        {#if canEdit}
          <div class="card-foot sticky" class:dirty={dirty.length > 0}>
            <button class="primary" disabled={dirty.length === 0 || saving === s.id}>
              {#if saving !== s.id}<Icon name="check" />{/if}{saving === s.id ? 'Saving…' : 'Save changes'}
            </button>
            {#if dirty.length > 0}
              <button type="button" onclick={() => discard(s)}>Discard</button>
              <span class="grow"></span>
              <span class="count">{dirty.length} unsaved change{dirty.length === 1 ? '' : 's'}</span>
            {:else if saved === s.id}
              <span class="ok-text"><Icon name="circle_ok" />Sent to {detail.instances.length} instance{detail.instances.length === 1 ? '' : 's'}</span>
            {/if}
          </div>
        {/if}
      {/if}
    </form>
  {/each}
{/if}
