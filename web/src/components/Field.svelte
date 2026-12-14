<script lang="ts">
  import type { Field } from '../lib/types'
  import Icon from './Icon.svelte'

  let {
    field,
    value = $bindable(),
    error = '',
    secretSet = false,
    remoteChanged = false,
    cleared = $bindable(false),
    disabled = false,
  }: {
    field: Field
    value: any
    error?: string
    secretSet?: boolean
    remoteChanged?: boolean
    cleared?: boolean
    disabled?: boolean
  } = $props()

  const id = $derived('f-' + field.key)
  const label = $derived(field.label || field.key)
  const off = $derived(disabled || !!field.readonly)
  const numStep = $derived(field.step ?? (field.type === 'int' ? 1 : 'any'))
  const isNum = (t?: string) => t === 'int' || t === 'float'

  // ---- json: edited as text ----
  let jsonText = $state('')
  let jsonError = $state('')
  $effect.pre(() => {
    if (field.type !== 'json') return
    const t = value === null || value === undefined ? '' : JSON.stringify(value, null, 2)
    try {
      if (JSON.stringify(JSON.parse(jsonText || 'null')) === JSON.stringify(value ?? null)) return
    } catch {}
    jsonText = t
  })
  function onJson(t: string) {
    jsonText = t
    if (!t.trim()) {
      jsonError = ''
      value = null
      return
    }
    try {
      value = JSON.parse(t)
      jsonError = ''
    } catch {
      jsonError = 'Not valid JSON yet'
    }
  }

  // ---- list items ----
  function cast(v: string, t = field.item): unknown {
    if (isNum(t)) return v === '' ? 0 : Number(v)
    if (t === 'bool') return v === 'true'
    return v
  }
  const blank = () => (isNum(field.item) ? 0 : field.item === 'bool' ? false : '')
  function setItem(i: number, v: string) {
    const items = [...(value ?? [])]
    items[i] = cast(v)
    value = items
  }
  const full = $derived(field.max_items !== undefined && (value?.length ?? 0) >= field.max_items)
  function addItem() {
    value = [...(value ?? []), blank()]
  }
  function removeItem(i: number) {
    value = (value ?? []).filter((_: unknown, j: number) => j !== i)
  }

  // ---- tags widget ----
  let tagText = $state('')
  function tagKey(e: KeyboardEvent) {
    if ((e.key === 'Enter' || e.key === ',') && tagText.trim()) {
      e.preventDefault()
      if (!full) value = [...(value ?? []), cast(tagText.trim())]
      tagText = ''
    } else if (e.key === 'Backspace' && !tagText && value?.length) {
      removeItem(value.length - 1)
    }
  }

  // ---- multiselect ----
  function toggleOpt(o: string) {
    const cur: string[] = value ?? []
    const has = cur.includes(o)
    if (!has && field.max_items !== undefined && cur.length >= field.max_items) return
    const next = has ? cur.filter((x) => x !== o) : [...cur, o]
    value = (field.options ?? []).filter((x) => next.includes(x))
  }

  // ---- map: edited as rows so keys can be renamed ----
  let rows = $state<[string, string][]>([])
  $effect.pre(() => {
    if (field.type !== 'map') return
    const obj = value ?? {}
    if (JSON.stringify(fromRows(rows, true)) === JSON.stringify(obj)) return
    rows = Object.entries(obj).map(([k, v]) => [k, String(v)])
  })
  function fromRows(rs: [string, string][], loose = false) {
    const o: Record<string, unknown> = {}
    for (const [k, v] of rs) if (k !== '' || loose) o[k] = cast(v)
    return o
  }
  function setRow(i: number, j: 0 | 1, v: string) {
    rows[i][j] = v
    value = fromRows(rows)
  }
  function addRow() {
    rows.push(['', field.item === 'bool' ? 'false' : isNum(field.item) ? '0' : ''])
  }
  function removeRow(i: number) {
    rows.splice(i, 1)
    value = fromRows(rows)
  }

  // ---- color ----
  const colorOk = (v: unknown) => typeof v === 'string' && /^#[0-9a-fA-F]{6}$/.test(v)

  const sliderShown = $derived(
    value === null || value === undefined ? '—' : `${field.type === 'float' ? Number(value).toLocaleString() : value}${field.unit ? ' ' + field.unit : ''}`,
  )
  const inputType = $derived(
    field.type === 'url' ? 'url' : field.type === 'email' ? 'email' : field.type === 'time' ? 'time' : field.type === 'date' ? 'date' : 'text',
  )
  const placeholder = $derived(field.placeholder ?? (field.type === 'duration' ? 'e.g. 30s, 5m, 1h' : field.type === 'url' ? 'https://' : ''))
</script>

<div class="field" class:invalid={!!error || !!jsonError}>
  <div class="label">
    <span class="name">
      <label for={id} id={id + '-l'}>{label}</label>
      {#if field.required}<span class="faint small">required</span>{/if}
      {#if field.readonly}<span class="badge" title="Only the app sets this">read only</span>{/if}
      {#if field.restart}<span class="badge warn" title="The app picks this up after a restart">restart</span>{/if}
      {#if remoteChanged}<span class="badge accent" title="Someone else changed this while you were editing">changed elsewhere</span>{/if}
    </span>
    {#if field.help}<div class="help">{field.help}</div>{/if}
  </div>
  <div class="control">
    {#if field.type === 'bool' && field.widget === 'checkbox'}
      <input {id} type="checkbox" bind:checked={value} disabled={off} />
    {:else if field.type === 'bool'}
      <input {id} class="switch" type="checkbox" role="switch" bind:checked={value} disabled={off} />
    {:else if field.type === 'enum' && (field.widget === 'segmented' || field.widget === 'radio')}
      <div class="segmented" role="radiogroup" aria-labelledby={id + '-l'}>
        {#each field.options ?? [] as o}
          <button type="button" role="radio" aria-checked={value === o} class:on={value === o} disabled={off} onclick={() => (value = o)}>{o}</button>
        {/each}
      </div>
    {:else if field.type === 'enum'}
      <select {id} bind:value disabled={off}>
        {#each field.options ?? [] as o}<option value={o}>{o}</option>{/each}
      </select>
    {:else if field.type === 'multiselect'}
      <div class="checks" role="group" aria-labelledby={id + '-l'}>
        {#each field.options ?? [] as o}
          {@const on = (value ?? []).includes(o)}
          <button type="button" class="opt" class:on aria-pressed={on} disabled={off} onclick={() => toggleOpt(o)}>{o}</button>
        {/each}
      </div>
    {:else if isNum(field.type) && field.widget === 'slider'}
      <div class="slider">
        <input {id} type="range" bind:value min={field.min as number} max={field.max as number} step={numStep} disabled={off} />
        <span class="val">{sliderShown}</span>
      </div>
    {:else if isNum(field.type)}
      <div class="input-wrap maxw">
        <input {id} type="number" bind:value min={field.min as number} max={field.max as number} step={numStep}
          placeholder={field.placeholder ?? ''} disabled={off} />
        {#if field.unit}<span class="unit">{field.unit}</span>{/if}
      </div>
    {:else if field.type === 'text' || (field.type === 'string' && field.widget === 'textarea')}
      <textarea {id} bind:value maxlength={field.max_len} placeholder={field.placeholder ?? ''} disabled={off}></textarea>
    {:else if field.type === 'json'}
      <textarea {id} class="code short" value={jsonText} disabled={off} oninput={(e) => onJson(e.currentTarget.value)}></textarea>
    {:else if field.type === 'color'}
      <div class="row nowrap">
        <span class="swatch" style="background:{colorOk(value) ? value : 'transparent'}">
          <input type="color" value={colorOk(value) ? value : '#000000'} disabled={off} aria-label={`${label} picker`}
            oninput={(e) => (value = e.currentTarget.value)} />
        </span>
        <input {id} class="mono maxw" bind:value placeholder="#rrggbb" disabled={off} />
      </div>
    {:else if field.type === 'secret'}
      <div class="row nowrap">
        <input {id} type="password" autocomplete="off" bind:value maxlength={field.max_len} disabled={off}
          placeholder={secretSet ? '•••••• set, type to replace' : 'not set'} />
        {#if secretSet && !cleared && !off}
          <button type="button" onclick={() => { value = ''; cleared = true }} title="Clear the stored value">Clear</button>
        {:else if cleared}
          <span class="badge warn">will be cleared</span>
        {/if}
      </div>
    {:else if field.type === 'list' && field.widget === 'tags'}
      <div class="chips">
        {#each value ?? [] as item, i}
          <span class="chip">{item}{#if !off}<button type="button" aria-label={`Remove ${item}`} onclick={() => removeItem(i)}><Icon name="x" size={12} /></button>{/if}</span>
        {/each}
        {#if !off}
          <input {id} bind:value={tagText} onkeydown={tagKey} placeholder={full ? 'full' : field.placeholder ?? 'Type and press Enter'}
            disabled={full} type={isNum(field.item) ? 'number' : 'text'} />
        {/if}
      </div>
    {:else if field.type === 'list'}
      <div>
        {#each value ?? [] as item, i}
          <div class="list-row">
            {#if field.item === 'bool'}
              <select value={String(item)} disabled={off} onchange={(e) => setItem(i, e.currentTarget.value)}>
                <option value="true">true</option><option value="false">false</option>
              </select>
            {:else}
              <input id={i === 0 ? id : undefined} type={isNum(field.item) ? 'number' : 'text'} value={item} disabled={off}
                oninput={(e) => setItem(i, e.currentTarget.value)} />
            {/if}
            {#if !off}<button type="button" class="sq" onclick={() => removeItem(i)} aria-label="Remove"><Icon name="trash" /></button>{/if}
          </div>
        {/each}
        {#if !off}<button type="button" onclick={addItem} disabled={full}><Icon name="plus" />Add</button>{/if}
      </div>
    {:else if field.type === 'map'}
      <div>
        {#each rows as r, i}
          <div class="map-row">
            <input id={i === 0 ? id : undefined} class="mono" value={r[0]} placeholder="key" disabled={off} oninput={(e) => setRow(i, 0, e.currentTarget.value)} />
            {#if field.item === 'bool'}
              <select value={r[1]} disabled={off} onchange={(e) => setRow(i, 1, e.currentTarget.value)}>
                <option value="true">true</option><option value="false">false</option>
              </select>
            {:else}
              <input type={isNum(field.item) ? 'number' : 'text'} value={r[1]} placeholder="value" disabled={off}
                oninput={(e) => setRow(i, 1, e.currentTarget.value)} />
            {/if}
            {#if !off}<button type="button" class="sq" onclick={() => removeRow(i)} aria-label="Remove"><Icon name="trash" /></button>{/if}
          </div>
        {/each}
        {#if !off}<button type="button" onclick={addRow} disabled={field.max_items !== undefined && rows.length >= field.max_items}><Icon name="plus" />Add entry</button>{/if}
      </div>
    {:else}
      <div class="input-wrap" class:maxw={field.type === 'time' || field.type === 'date' || field.type === 'duration'}>
        <input {id} type={inputType} bind:value maxlength={field.max_len} pattern={field.pattern} {placeholder} disabled={off}
          class:mono={field.type === 'duration'} />
        {#if field.unit}<span class="unit">{field.unit}</span>{/if}
      </div>
    {/if}
    {#if error}<div class="error">{error}</div>{/if}
    {#if jsonError}<div class="error">{jsonError}</div>{/if}
  </div>
</div>
