<script lang="ts">
  import { api } from '../lib/api'
  import { go } from '../lib/router.svelte'
  import { ask, toast } from '../lib/ui.svelte'
  import type { AppDetail } from '../lib/types'
  import KeyReveal from '../components/KeyReveal.svelte'
  import Icon from '../components/Icon.svelte'

  let { detail, publicUrl }: { detail: AppDetail; publicUrl?: string } = $props()
  let newKey = $state('')
  const base = $derived(publicUrl || location.origin)

  async function rotate() {
    const ok = await ask({
      title: 'Make a new key?',
      body: 'The current key stops working right away and connected instances are disconnected.',
      confirm: 'Make new key',
      danger: true,
    })
    if (!ok) return
    try {
      newKey = (await api<{ key: string }>('POST', `/apps/${encodeURIComponent(detail.app.slug)}/key`)).key
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }

  async function remove() {
    const typed = await ask({
      title: `Delete ${detail.app.name}?`,
      body: 'This removes the app, its settings, history and stats. It cannot be undone.',
      confirm: 'Delete app',
      danger: true,
      input: { label: `Type ${detail.app.slug} to confirm`, mustEqual: detail.app.slug },
    })
    if (typed !== detail.app.slug) return
    try {
      await api('DELETE', `/apps/${encodeURIComponent(detail.app.slug)}`)
      toast(`Deleted ${detail.app.name}`)
      go('/')
    } catch (e: any) {
      toast(e.message, 'error')
    }
  }
</script>

<div class="card flush">
  <div class="card-head"><h2>Connected instances</h2><span class="badge" class:on={detail.instances.length > 0}>{detail.instances.length}</span></div>
  {#if detail.instances.length === 0}
    <div class="empty"><Icon name="plug" size={24} /><p>None connected.</p></div>
  {:else}
    <div class="table-wrap">
      <table>
        <thead><tr><th>Instance</th><th>SDK</th><th>Connected</th><th>Applied rev</th></tr></thead>
        <tbody>
          {#each detail.instances as i (i.instance)}
            <tr>
              <td class="mono">{i.instance}</td>
              <td class="mono muted">{i.sdk || '—'}</td>
              <td>{new Date(i.connected_at).toLocaleString()}</td>
              <td>{i.acked_rev}{#if i.acked_rev < detail.rev}{' '}<span class="badge warn">catching up</span>{/if}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</div>

<div class="card">
  <div class="card-head">
    <div><h2>API key</h2><div class="desc">Shown once when made. If it is lost, make a new one.</div></div>
    <button onclick={rotate}><Icon name="key" />Make a new key</button>
  </div>
  {#if newKey}<KeyReveal slug={detail.app.slug} keyValue={newKey} {publicUrl} />{/if}
</div>

<div class="card">
  <div class="card-head"><div><h2>Stats</h2><div class="desc">Shown on the Stats tab.</div></div></div>
  <p class="small muted">Go:</p>
  <pre>cli.Gauge("players.online", float64(n))   // a value right now
cli.Count("commands.run", 1)              // adds up between flushes</pre>
  <p class="small muted">HTTP:</p>
  <pre>curl -X POST -H "Authorization: Bearer $AYAR_KEY" {base}/v1/metrics \
  -d '[&#123;"name":"cpu.percent","value":12.5&#125;]'</pre>
</div>

<div class="card">
  <div class="card-head">
    <div><h2>Integration guide</h2><div class="desc">skill.md, served by this server.</div></div>
    <a class="btn" href="/skill.md" target="_blank" rel="noopener"><Icon name="external" />Open skill.md</a>
  </div>
  <pre>curl {base}/skill.md</pre>
</div>

<div class="card">
  <div class="card-head">
    <div><h2>Delete app</h2><div class="desc">Removes the app, its settings, history and stats.</div></div>
    <button class="danger" onclick={remove}><Icon name="trash" />Delete {detail.app.slug}</button>
  </div>
</div>
