<script lang="ts">
  import { onMount } from 'svelte'
  import { api } from '../lib/api'
  import { onEvent } from '../lib/events'
  import { show, timeAgo } from '../lib/format'
  import { ask, toast } from '../lib/ui.svelte'
  import type { Change } from '../lib/types'
  import Icon from '../components/Icon.svelte'

  let { slug, canEdit = true, scopeLabel }: { slug: string; canEdit?: boolean; scopeLabel?: string } = $props()
  let rows = $state<Change[] | null>(null)
  let more = $state(true)
  let error = $state('')
  let busy = $state(0)
  const page = 50

  async function load(before = 0) {
    try {
      const got = await api<Change[]>('GET', `/apps/${encodeURIComponent(slug)}/history?limit=${page}&before=${before}`)
      rows = before ? [...(rows ?? []), ...got] : got
      more = got.length === page
    } catch (e: any) {
      error = e.message
    }
  }

  onMount(() => {
    load()
    return onEvent((e) => {
      if (e.app === slug && e.type === 'change') load()
    })
  })

  async function revert(c: Change) {
    const ok = await ask({
      title: `Revert ${c.key}?`,
      body: c.old == null
        ? c.scope ? `The override for ${c.scope} is removed, so it follows the global value again.` : 'It goes back to its default value.'
        : `It goes back to ${JSON.stringify(c.old)}${c.scope ? ` for ${c.scope}` : ''}.`,
      confirm: 'Revert',
    })
    if (!ok) return
    busy = c.id
    try {
      await api('POST', `/apps/${encodeURIComponent(slug)}/history/${c.id}/revert`)
      toast(`Reverted ${c.key}`)
    } catch (e: any) {
      toast(e.message, 'error')
    } finally {
      busy = 0
    }
  }
</script>

{#if error}<p class="error">{error}</p>{/if}
{#if rows === null}
  <p class="muted">Loading…</p>
{:else if rows.length === 0}
  <div class="card empty"><Icon name="history" size={24} /><p>No changes yet.</p></div>
{:else}
  <div class="card flush table-wrap">
    <table>
      <thead><tr><th>When</th><th>Rev</th><th>Setting</th><th>From</th><th>To</th><th>By</th><th></th></tr></thead>
      <tbody>
        {#each rows as c (c.id)}
          <tr>
            <td class="nowrap" title={new Date(c.at * 1000).toLocaleString()}>{timeAgo(c.at)}</td>
            <td class="num muted">{c.rev}</td>
            <td><span class="mono">{c.key}</span>{#if c.scope}{' '}<a class="badge accent" title={`Override for this ${(scopeLabel ?? 'scope').toLowerCase()}`}
              href={`#/apps/${encodeURIComponent(slug)}/scopes/${encodeURIComponent(c.scope)}`}>{scopeLabel ?? 'scope'}: {c.scope}</a>{/if}{#if c.note}<div class="sub">{c.note}</div>{/if}</td>
            <td class="val muted">{c.old === null || c.old === undefined ? (c.scope ? 'global' : '—') : show(c.old)}</td>
            <td class="val">{c.scope && (c.new === null || c.new === undefined) ? 'global' : show(c.new)}</td>
            <td>{c.actor}</td>
            <td class="end">{#if canEdit}<button disabled={busy === c.id} onclick={() => revert(c)}><Icon name="undo" />Revert</button>{/if}</td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
  {#if more}<button onclick={() => load(rows![rows!.length - 1].id)}>Older</button>{/if}
{/if}
