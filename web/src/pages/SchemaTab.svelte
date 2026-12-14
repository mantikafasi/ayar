<script lang="ts">
  import { api } from '../lib/api'
  import { toast } from '../lib/ui.svelte'
  import type { AppDetail } from '../lib/types'
  import Icon from '../components/Icon.svelte'

  let { detail, onchange }: { detail: AppDetail; onchange: () => void } = $props()
  let text = $state('')
  let error = $state('')
  let info = $state('')
  let busy = $state(false)

  $effect.pre(() => {
    text = detail.schema ? JSON.stringify(detail.schema, null, 2) : ''
  })

  async function upload() {
    error = ''
    info = ''
    try {
      JSON.parse(text)
    } catch {
      error = 'Not valid JSON.'
      return
    }
    busy = true
    try {
      const r = await api<{ changed: boolean }>('PUT', `/apps/${encodeURIComponent(detail.app.slug)}/schema`, text, true)
      info = r.changed ? 'Saved. New keys got their defaults; values that no longer fit were reset (see History).' : ''
      toast(r.changed ? 'Schema saved' : 'No change', r.changed ? 'ok' : 'info')
      onchange()
    } catch (e: any) {
      error = e.message
    } finally {
      busy = false
    }
  }

  async function fromFile(e: Event) {
    const f = (e.currentTarget as HTMLInputElement).files?.[0]
    if (f) text = await f.text()
  }
</script>

<div class="card">
  <div class="card-head">
    <div><h2>Schema</h2><div class="desc">Connected Go apps send their schema on connect, which replaces this.</div></div>
    <span class="mono muted" title="Schema hash">{detail.app.schema_hash ? detail.app.schema_hash.slice(0, 12) : 'no hash'}</span>
  </div>
  <textarea class="code tall" bind:value={text} spellcheck="false"></textarea>
  {#if error}<p class="error">{error}</p>{/if}
  {#if info}<div class="notice success">{info}</div>{/if}
  <div class="card-foot">
    <button class="primary" onclick={upload} disabled={busy}><Icon name="check" />Save schema</button>
    <label class="btn"><Icon name="upload" />Load file<input type="file" accept=".json,application/json" onchange={fromFile} hidden /></label>
    <span class="grow"></span>
    <a class="ext" href="/skill/schema.md" target="_blank" rel="noopener">Schema reference<Icon name="external" size={14} /></a>
  </div>
</div>
