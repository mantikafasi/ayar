<script lang="ts">
  // One dashboard panel: fetches its series for the chosen range and draws them.
  import { api } from '../lib/api'
  import { fmtNum } from '../lib/num'
  import type { Bucket, Panel } from '../lib/types'
  import Chart, { type Line } from './Chart.svelte'

  let { slug, panel, range, tick }: { slug: string; panel: Panel; range: string; tick: number } = $props()

  interface Result {
    from: number
    to: number
    step: number
    buckets: Bucket[]
  }

  let res = $state<{ from: number; to: number; step: number; lines: Line[] } | null>(null)
  let error = $state('')
  const colors = ['var(--c1)', 'var(--c2)', 'var(--c4)', 'var(--c3)', 'var(--c5)', 'var(--c6)']
  const type = $derived(panel.type ?? 'line')
  const agg = $derived(panel.agg ?? 'avg')
  const points = $derived(type === 'bar' ? 48 : type === 'stat' || type === 'gauge' ? 40 : 120)

  async function load() {
    try {
      const rs = await Promise.all(
        panel.metrics.map((m) =>
          api<Result>('GET', `/apps/${encodeURIComponent(slug)}/metrics/query?name=${encodeURIComponent(m)}&agg=${agg}&range=${range}&points=${points}`),
        ),
      )
      const r0 = rs[0]
      res = {
        from: r0.from,
        to: r0.to,
        step: r0.step,
        lines: rs.map((r, i) => ({ name: panel.metrics[i], color: colors[i % colors.length], buckets: r.buckets ?? [] })),
      }
      error = ''
    } catch (e: any) {
      error = e.message
    }
  }

  $effect(() => {
    range
    tick
    panel
    load()
  })

  const latest = $derived.by(() => {
    const b = res?.lines[0]?.buckets
    return b && b.length ? b[b.length - 1].v : null
  })
  const empty = $derived(!!res && res.lines.every((l) => l.buckets.length === 0))
  const gMin = $derived(panel.min ?? 0)
  const gMax = $derived(panel.max ?? 100)
  const frac = $derived(latest === null ? 0 : Math.min(1, Math.max(0, (latest - gMin) / Math.max(1e-12, gMax - gMin))))
  const gaugeColor = $derived(frac > 0.9 ? 'var(--danger)' : frac > 0.75 ? 'var(--warn)' : 'var(--accent)')
  const arc = (f: number) => {
    const a = Math.PI * (1 - f)
    return `${(60 + 48 * Math.cos(a)).toFixed(2)},${(58 - 48 * Math.sin(a)).toFixed(2)}`
  }
  const title = $derived(panel.title || panel.metrics.join(', '))
</script>

<div class="panel" class:w2={panel.width === 2} class:w3={panel.width === 3}>
  <div class="ph">
    <span class="t" title={panel.metrics.join(', ')}>{title}</span>
    <span class="badge">{agg}</span>
  </div>
  {#if error}
    <p class="error">{error}</p>
  {:else if !res}
    <div class="hold" class:short={type === 'stat' || type === 'gauge'}>Loading…</div>
  {:else if type === 'stat'}
    <div class="stat-big">{fmtNum(latest, panel.unit)}</div>
    {#if !empty}
      <Chart lines={res.lines.slice(0, 1)} from={res.from} to={res.to} step={res.step} height={44} spark />
    {:else}
      <div class="hold spark">No data in this range</div>
    {/if}
  {:else if type === 'gauge'}
    <svg class="gauge" viewBox="0 0 120 70" role="img" aria-label={`${title}: ${fmtNum(latest, panel.unit)}`}>
      <path d="M12,58 A48,48 0 0 1 108,58" fill="none" stroke="var(--border)" stroke-width="8" />
      {#if latest !== null && frac > 0}
        <path d={`M12,58 A48,48 0 0 1 ${arc(frac)}`} fill="none" stroke={gaugeColor} stroke-width="8" />
      {/if}
      <text class="v" x="60" y="54" text-anchor="middle">{fmtNum(latest, panel.unit)}</text>
      <text class="lim" x="12" y="69" text-anchor="middle">{fmtNum(gMin)}</text>
      <text class="lim" x="108" y="69" text-anchor="middle">{fmtNum(gMax)}</text>
    </svg>
  {:else if empty}
    <div class="hold">No data in this range</div>
  {:else}
    {#if res.lines.length === 1}<div class="now">{fmtNum(latest, panel.unit)}</div>{/if}
    <Chart lines={res.lines} type={type as 'line' | 'area' | 'bar'} unit={panel.unit} from={res.from} to={res.to} step={res.step} min={panel.min} max={panel.max} />
    {#if res.lines.length > 1}
      <div class="legend">
        {#each res.lines as l}<span><i style="background:{l.color}"></i>{l.name} <strong>{fmtNum(l.buckets.at(-1)?.v, panel.unit)}</strong></span>{/each}
      </div>
    {/if}
  {/if}
</div>
