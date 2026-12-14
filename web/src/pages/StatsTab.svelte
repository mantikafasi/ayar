<script lang="ts">
  import { onMount } from 'svelte'
  import { api } from '../lib/api'
  import { onEvent, onReconnect } from '../lib/events'
  import { fmtNum } from '../lib/num'
  import { timeAgo } from '../lib/format'
  import type { AppDetail, MetricsInfo, Panel } from '../lib/types'
  import StatPanel from '../components/StatPanel.svelte'
  import Icon from '../components/Icon.svelte'

  let { detail }: { detail: AppDetail } = $props()
  const slug = $derived(detail.app.slug)

  const ranges = ['15m', '1h', '6h', '24h', '7d']
  let range = $state(localStorage.getItem('ayar.range') ?? '1h')
  let tick = $state(0)
  let info = $state<MetricsInfo | null>(null)
  let error = $state('')
  let live = $state(true)

  async function loadInfo() {
    try {
      info = await api<MetricsInfo>('GET', `/apps/${encodeURIComponent(slug)}/metrics`)
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }

  function refresh() {
    tick++
    loadInfo()
  }

  onMount(() => {
    loadInfo()
    let pending = false
    const offE = onEvent((e) => {
      if (e.app !== slug || e.type !== 'metrics' || !live || pending) return
      pending = true
      setTimeout(() => {
        pending = false
        refresh()
      }, 300)
    })
    const offR = onReconnect(refresh)
    const iv = setInterval(() => live && refresh(), 30000)
    return () => {
      offE()
      offR()
      clearInterval(iv)
    }
  })

  function pick(r: string) {
    range = r
    localStorage.setItem('ayar.range', r)
  }

  const panels = $derived.by((): Panel[] => {
    if (!info) return []
    if (info.panels && info.panels.length) return info.panels
    return info.series.map((s) => ({ metrics: [s.name], type: 'area', agg: 'avg' }))
  })
  const fromSchema = $derived(!!info?.panels?.length)
</script>

<div class="toolbar">
  <div class="segmented" role="radiogroup" aria-label="Time range">
    {#each ranges as r}
      <button type="button" role="radio" aria-checked={range === r} class:on={range === r} onclick={() => pick(r)}>{r}</button>
    {/each}
  </div>
  <div class="row">
    <label class="switch-row"><input type="checkbox" class="switch" role="switch" bind:checked={live} />Live</label>
    <button onclick={refresh}><Icon name="refresh" />Refresh</button>
  </div>
</div>

{#if error}<p class="error">{error}</p>{/if}
{#if info === null}
  <p class="muted">Loading…</p>
{:else if info.series.length === 0}
  <div class="card empty">
    <Icon name="chart" size={24} />
    <p>No stats yet. Send them with <code>cli.Gauge("players.online", n)</code> from Go, or POST to <code>/v1/metrics</code>.</p>
  </div>
{:else}
  {#key slug}
    <div class="panels">
      {#each panels as p, i (i + ':' + p.metrics.join(','))}
        <StatPanel {slug} panel={p} {range} {tick} />
      {/each}
    </div>
  {/key}

  <div class="card flush">
    <div class="card-head">
      <h2>Series</h2>
      <span class="muted small">{fromSchema ? 'layout from the app' : 'one chart per series'} · kept {info.retention_days} days</span>
    </div>
    <div class="table-wrap">
      <table>
        <thead><tr><th>Series</th><th class="num">Latest</th><th>Updated</th><th class="num">Points</th></tr></thead>
        <tbody>
          {#each info.series as s (s.name)}
            <tr>
              <td class="mono">{s.name}</td>
              <td class="num">{fmtNum(s.last)}</td>
              <td class="muted">{timeAgo(Math.floor(s.last_ts / 1000))}</td>
              <td class="num muted">{s.count.toLocaleString()}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  </div>
{/if}
