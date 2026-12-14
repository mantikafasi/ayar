<script lang="ts">
  import { onMount } from 'svelte'
  import { api } from '../lib/api'
  import { timeAgo, unix } from '../lib/format'
  import { ask, toast } from '../lib/ui.svelte'
  import type { Channel, ChannelKind } from '../lib/types'
  import Modal from '../components/Modal.svelte'
  import Icon from '../components/Icon.svelte'

  let list = $state<Channel[] | null>(null)
  let error = $state('')
  let testing = $state(0)

  async function load() {
    try {
      list = await api<Channel[]>('GET', '/admin/channels')
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }
  onMount(load)

  const kinds: [ChannelKind, string, string][] = [
    ['discord', 'Discord webhook', 'https://discord.com/api/webhooks/…'],
    ['slack', 'Slack webhook', 'https://hooks.slack.com/services/…'],
    ['webhook', 'Webhook (JSON POST)', 'https://example.com/hooks/alerts'],
  ]
  const kindName = (k: string) => kinds.find((x) => x[0] === k)?.[1] ?? k

  let draft = $state<{ id: number; name: string; kind: ChannelKind; url: string; error: string; busy: boolean } | null>(null)

  async function save() {
    const d = draft
    if (!d) return
    d.busy = true
    d.error = ''
    try {
      if (d.id) {
        const body: Record<string, string> = { name: d.name.trim() }
        if (d.url.trim()) body.url = d.url.trim()
        await api('PATCH', `/admin/channels/${d.id}`, body)
      } else {
        await api('POST', '/admin/channels', { name: d.name.trim(), kind: d.kind, url: d.url.trim() })
      }
      toast(d.id ? `Saved ${d.name.trim()}` : `Added ${d.name.trim()}`)
      draft = null
      load()
    } catch (e: any) {
      d.error = e.message
      d.busy = false
    }
  }

  async function test(c: Channel) {
    testing = c.id
    try {
      await api('POST', `/admin/channels/${c.id}/test`)
      toast(`Test message sent to ${c.name}`)
    } catch (e: any) {
      toast(`${c.name}: ${e.message}`, 'error', 6000)
    } finally {
      testing = 0
    }
  }

  async function remove(c: Channel) {
    const ok = await ask({
      title: `Delete ${c.name}?`,
      body: 'Alert rules that send to it stop sending there. The rules themselves stay.',
      confirm: 'Delete',
      danger: true,
    })
    if (!ok) return
    try {
      await api('DELETE', `/admin/channels/${c.id}`)
      toast(`Deleted ${c.name}`)
      load()
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }
</script>

<div class="page-head">
  <div>
    <h1>Notifications</h1>
    <div class="sub">Channels for alert rules. Users pick them by name; only admins see the URLs.</div>
  </div>
  <button class="primary" onclick={() => (draft = { id: 0, name: '', kind: 'discord', url: '', error: '', busy: false })}><Icon name="plus" />New channel</button>
</div>

{#if error}<p class="error">{error}</p>{/if}
{#if list === null}
  <p class="muted">Loading…</p>
{:else if list.length === 0}
  <div class="card empty"><Icon name="bell" size={24} /><p>No channels yet.</p></div>
{:else}
  <div class="card flush table-wrap">
    <table>
      <thead><tr><th>Name</th><th>Kind</th><th>Sends to</th><th>Added</th><th></th></tr></thead>
      <tbody>
        {#each list as c (c.id)}
          <tr>
            <td><strong>{c.name}</strong></td>
            <td><span class="badge">{c.kind}</span></td>
            <td class="mono muted">{c.target}</td>
            <td class="muted">{timeAgo(unix(c.created_at))}</td>
            <td class="end">
              <button disabled={testing === c.id} onclick={() => test(c)}><Icon name="send" />{testing === c.id ? 'Sending…' : 'Send test'}</button>
              <button onclick={() => (draft = { id: c.id, name: c.name, kind: c.kind, url: '', error: '', busy: false })}><Icon name="edit" />Edit</button>
              <button class="danger" onclick={() => remove(c)} aria-label={`Delete ${c.name}`}><Icon name="trash" />Delete</button>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

{#if draft}
  <Modal title={draft.id ? `Edit ${draft.name || 'channel'}` : 'New channel'} onclose={() => (draft = null)} onsubmit={save}>
    <label class="stack"><span class="lbl">Name</span>
      <input bind:value={draft.name} required maxlength="100" placeholder="Ops Discord" autocomplete="off" /></label>
    <label class="stack"><span class="lbl">Kind</span>
      <select bind:value={draft.kind} disabled={!!draft.id}>
        {#each kinds as [k, name]}<option value={k}>{name}</option>{/each}
      </select></label>
    <label class="stack"><span class="lbl">URL</span>
      <input type="url" class="mono" bind:value={draft.url} required={!draft.id} autocomplete="off"
        placeholder={draft.id ? 'Leave empty to keep the current URL' : kinds.find((x) => x[0] === draft?.kind)?.[2]} /></label>
    <p class="help">Treated as a password: stored encrypted when the server has a secret key, and not shown again.
      {#if draft.kind === 'webhook'}Receives a JSON POST with the rule, state and value.{:else}Messages arrive as a {kindName(draft.kind)} post.{/if}</p>
    {#if draft.error}<p class="error">{draft.error}</p>{/if}
    {#snippet actions()}
      <button type="button" onclick={() => (draft = null)}>Cancel</button>
      <button class="primary" disabled={draft?.busy}>{draft?.id ? 'Save' : 'Add channel'}</button>
    {/snippet}
  </Modal>
{/if}
