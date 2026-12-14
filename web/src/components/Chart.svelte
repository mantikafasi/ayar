<script module lang="ts">
  import type { Bucket } from '../lib/types'
  export interface Line {
    name: string
    color: string
    buckets: Bucket[]
  }
</script>

<script lang="ts">
  // A small time-series chart: line, area or bar, with a hover readout.
  import { fmtNum, fmtTime, fmtWhen, niceTicks } from '../lib/num'

  let {
    lines,
    type = 'line',
    unit = '',
    from,
    to,
    step,
    min,
    max,
    height = 170,
    spark = false,
  }: {
    lines: Line[]
    type?: 'line' | 'area' | 'bar'
    unit?: string
    from: number
    to: number
    step: number
    min?: number
    max?: number
    height?: number
    spark?: boolean
  } = $props()

  let width = $state(400)
  let hover = $state<number | null>(null) // bucket ts under the pointer

  const padL = $derived(spark ? 0 : 44)
  const padR = $derived(spark ? 0 : 8)
  const padT = $derived(spark ? 2 : 8)
  const padB = $derived(spark ? 2 : 20)
  const plotW = $derived(Math.max(10, width - padL - padR))
  const plotH = $derived(height - padT - padB)

  const values = $derived(lines.flatMap((l) => l.buckets.map((b) => b.v)))
  const yTicks = $derived.by(() => {
    let lo = min ?? Math.min(...values, type === 'bar' ? 0 : Infinity)
    let hi = max ?? Math.max(...values)
    if (!values.length) {
      lo = min ?? 0
      hi = max ?? 1
    }
    if (min === undefined && lo > 0 && lo < (hi - lo) * 0.6) lo = 0
    return niceTicks(lo, hi)
  })
  const y0 = $derived(min ?? yTicks[0])
  const y1 = $derived(max ?? yTicks[yTicks.length - 1])
  const x = (ts: number) => padL + ((ts - from) / Math.max(1, to - from)) * plotW
  const y = (v: number) => padT + plotH - ((Math.min(Math.max(v, y0), y1) - y0) / Math.max(1e-12, y1 - y0)) * plotH

  // Paths break where buckets are missing (more than two steps apart).
  function segments(bs: Bucket[]): Bucket[][] {
    const out: Bucket[][] = []
    let cur: Bucket[] = []
    for (const b of bs) {
      if (cur.length && b.ts - cur[cur.length - 1].ts > step * 2.01) {
        out.push(cur)
        cur = []
      }
      cur.push(b)
    }
    if (cur.length) out.push(cur)
    return out
  }
  const linePath = (seg: Bucket[]) => seg.map((b, i) => `${i ? 'L' : 'M'}${x(b.ts + step / 2).toFixed(1)},${y(b.v).toFixed(1)}`).join('')
  const areaPath = (seg: Bucket[]) => {
    const base = y(Math.max(y0, Math.min(0, y1)))
    const first = x(seg[0].ts + step / 2).toFixed(1)
    const last = x(seg[seg.length - 1].ts + step / 2).toFixed(1)
    return `${linePath(seg)}L${last},${base}L${first},${base}Z`
  }

  const xTicks = $derived.by(() => {
    const n = Math.max(2, Math.min(6, Math.floor(plotW / 90)))
    return Array.from({ length: n }, (_, i) => from + ((to - from) * (i + 0.5)) / n)
  })

  const barW = $derived(Math.max(1, (step / Math.max(1, to - from)) * plotW * (lines.length > 1 ? 0.8 / lines.length : 0.75)))

  function move(e: PointerEvent) {
    const r = (e.currentTarget as SVGElement).getBoundingClientRect()
    const px = ((e.clientX - r.left) / r.width) * width
    if (px < padL || px > padL + plotW) return (hover = null)
    const ts = from + ((px - padL) / plotW) * (to - from)
    hover = Math.floor((ts - from) / step) * step + from
  }

  const hoverRows = $derived(
    hover === null
      ? []
      : lines.map((l) => ({ name: l.name, color: l.color, b: l.buckets.find((b) => b.ts === hover) })).filter((r) => r.b),
  )
  const tipLeft = $derived(hover === null ? 0 : x(hover + step / 2))
</script>

<div class="chart-wrap" bind:clientWidth={width}>
  <svg class="chart" viewBox={`0 0 ${width} ${height}`} {height} role="img" aria-label={lines.map((l) => l.name).join(', ')}
    onpointermove={spark ? undefined : move} onpointerleave={() => (hover = null)}>
    {#if !spark}
      <g class="grid">
        {#each yTicks as t}
          {#if t >= y0 && t <= y1}
            <line x1={padL} x2={padL + plotW} y1={y(t)} y2={y(t)} />
            <text x={padL - 6} y={y(t) + 3} text-anchor="end">{fmtNum(t)}</text>
          {/if}
        {/each}
      </g>
      {#each xTicks as t}
        <text x={x(t)} y={height - 5} text-anchor="middle">{fmtTime(t, to - from)}</text>
      {/each}
    {/if}

    {#each lines as l, li (l.name)}
      {#if type === 'bar'}
        {#each l.buckets as b (b.ts)}
          {@const bx = x(b.ts + step / 2) - (barW * lines.length) / 2 + li * barW}
          {@const base = y(Math.max(y0, Math.min(0, y1)))}
          <rect x={bx} y={Math.min(y(b.v), base)} width={barW} height={Math.max(1, Math.abs(base - y(b.v)))}
            fill={l.color} opacity={hover === null || hover === b.ts ? 0.9 : 0.45} />
        {/each}
      {:else}
        {#each segments(l.buckets) as seg}
          {#if type === 'area' || spark}
            <path d={areaPath(seg)} fill={l.color} opacity={spark ? 0.14 : 0.16} />
          {/if}
          <path d={linePath(seg)} fill="none" stroke={l.color} stroke-width="1.5" stroke-linejoin="round" />
          {#if seg.length === 1}
            <circle cx={x(seg[0].ts + step / 2)} cy={y(seg[0].v)} r="2.5" fill={l.color} />
          {/if}
        {/each}
      {/if}
    {/each}

    {#if hover !== null && hoverRows.length}
      <line x1={tipLeft} x2={tipLeft} y1={padT} y2={padT + plotH} stroke="var(--border-strong)" stroke-dasharray="3 3" />
      {#if type !== 'bar'}
        {#each hoverRows as r}
          <circle cx={tipLeft} cy={y(r.b!.v)} r="3" fill={r.color} stroke="var(--panel)" stroke-width="1" />
        {/each}
      {/if}
    {/if}
  </svg>
  {#if hover !== null && hoverRows.length}
    <div class="tip" style={`top:${padT}px;${tipLeft > width / 2 ? `right:${width - tipLeft + 10}px` : `left:${tipLeft + 10}px`}`}>
      <div class="faint">{fmtWhen(hover)}</div>
      {#each hoverRows as r}
        <div><i style="background:{r.color}"></i>{lines.length > 1 ? r.name + ': ' : ''}<strong>{fmtNum(r.b!.v, unit)}</strong></div>
      {/each}
    </div>
  {/if}
</div>
