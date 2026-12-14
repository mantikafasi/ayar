// Number and time formatting for charts.

export function fmtNum(v: number | null | undefined, unit = ''): string {
  if (v === null || v === undefined || !isFinite(v)) return '—'
  const a = Math.abs(v)
  let s: string
  if (a >= 10000) s = new Intl.NumberFormat(undefined, { notation: 'compact', maximumFractionDigits: 1 }).format(v)
  else if (a >= 100 || Number.isInteger(v)) s = Math.round(v).toLocaleString()
  else if (a >= 1) s = v.toLocaleString(undefined, { maximumFractionDigits: 2 })
  else s = v.toLocaleString(undefined, { maximumSignificantDigits: 3 })
  if (!unit) return s
  return unit === '%' ? s + '%' : s + ' ' + unit
}

// niceTicks gives about n round numbers that cover [lo, hi].
export function niceTicks(lo: number, hi: number, n = 4): number[] {
  if (!isFinite(lo) || !isFinite(hi)) return [0, 1]
  if (lo === hi) {
    const pad = Math.abs(lo) * 0.1 || 1
    lo -= pad
    hi += pad
  }
  const raw = (hi - lo) / n
  const mag = Math.pow(10, Math.floor(Math.log10(raw)))
  const step = [1, 2, 2.5, 5, 10].map((m) => m * mag).find((s) => s >= raw) ?? 10 * mag
  const start = Math.floor(lo / step) * step
  const out: number[] = []
  for (let t = start; t <= hi + step * 0.5 && out.length < 12; t += step) out.push(+t.toFixed(10))
  if (out[out.length - 1] < hi) out.push(+(out[out.length - 1] + step).toFixed(10))
  return out
}

export function fmtTime(ms: number, spanMs: number): string {
  const d = new Date(ms)
  if (spanMs > 2 * 86400e3) return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' }) + ' ' + d.toLocaleTimeString(undefined, { hour: '2-digit' })
  return d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
}

export function fmtWhen(ms: number): string {
  return new Date(ms).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit' })
}
