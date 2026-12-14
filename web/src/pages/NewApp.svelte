<script lang="ts">
  import { api } from '../lib/api'
  import KeyReveal from '../components/KeyReveal.svelte'
  import { loadApps } from '../lib/state.svelte'
  import Icon from '../components/Icon.svelte'

  let { publicUrl }: { publicUrl?: string } = $props()
  let name = $state('')
  let slug = $state('')
  let slugTouched = $state(false)
  let schemaText = $state('')
  let error = $state('')
  let busy = $state(false)
  let created = $state<{ slug: string; key: string } | null>(null)

  $effect(() => {
    if (!slugTouched) {
      slug = name.toLowerCase().trim().replace(/[^a-z0-9_-]+/g, '-').replace(/^[^a-z]+/, '').replace(/-+$/, '').slice(0, 63)
    }
  })

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    error = ''
    let schema: unknown = undefined
    if (schemaText.trim()) {
      try {
        schema = JSON.parse(schemaText)
      } catch {
        error = 'The schema is not valid JSON.'
        return
      }
    }
    busy = true
    try {
      created = await api('POST', '/apps', { name, slug, schema })
      loadApps()
    } catch (err: any) {
      error = err.message
    } finally {
      busy = false
    }
  }
</script>

<div class="crumb"><a href="#/">Apps</a> /</div>
<div class="page-head"><h1>New app</h1></div>

{#if created}
  <div class="maxw-form">
    <KeyReveal slug={created.slug} keyValue={created.key} {publicUrl} />
    <a class="btn primary" href={'#/apps/' + encodeURIComponent(created.slug)}>Open {created.slug}</a>
  </div>
{:else}
  <form class="card maxw-form" onsubmit={submit}>
    <div class="field">
      <div class="label"><label class="name" for="na-name">Name</label></div>
      <div class="control"><input id="na-name" bind:value={name} placeholder="Music bot" required /></div>
    </div>
    <div class="field">
      <div class="label"><label class="name" for="na-slug">ID</label>
        <div class="help">Used in URLs and the key: a-z, 0-9, - and _.</div></div>
      <div class="control"><input id="na-slug" class="mono" bind:value={slug} oninput={() => (slugTouched = true)} pattern="[a-z][a-z0-9_\-]*" required /></div>
    </div>
    <div class="field">
      <div class="label"><label class="name" for="na-schema">Schema</label>
        <div class="help">Optional. Go apps send their own on connect.</div></div>
      <div class="control"><textarea id="na-schema" class="code" bind:value={schemaText} placeholder={'{ "sections": [ { "id": "general", "fields": [ … ] } ] }'}></textarea></div>
    </div>
    {#if error}<p class="error">{error}</p>{/if}
    <div class="card-foot"><button class="primary" disabled={busy}><Icon name="plus" />Create app</button><a class="btn" href="#/">Cancel</a></div>
  </form>
{/if}
