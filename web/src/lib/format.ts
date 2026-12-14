export function timeAgo(unix: number): string {
  const s = Math.max(0, Math.floor(Date.now() / 1000 - unix))
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return new Date(unix * 1000).toLocaleString()
}

export function show(v: unknown): string {
  if (v === undefined) return '—'
  if (typeof v === 'string') return v === '' ? '(empty)' : v
  return JSON.stringify(v)
}

export function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b)
}

// A time from the API as unix seconds: numbers pass through, RFC 3339 strings are parsed.
export function unix(t: number | string | null | undefined): number {
  if (t == null || t === '') return 0
  if (typeof t === 'number') return t
  const ms = Date.parse(t)
  return isNaN(ms) ? 0 : Math.floor(ms / 1000)
}

// A length of time in seconds, short: 45s, 5m, 2h, 1h30m.
export function dur(secs: number): string {
  secs = Math.round(secs)
  if (secs < 60) return `${secs}s`
  if (secs < 3600) return secs % 60 ? `${Math.floor(secs / 60)}m${secs % 60}s` : `${secs / 60}m`
  const m = Math.floor((secs % 3600) / 60)
  return `${Math.floor(secs / 3600)}h${m ? m + 'm' : ''}`
}

// The value a field shows when it has none yet.
export function zero(f: { type: string; default?: unknown; options?: string[] }): unknown {
  if (f.default !== undefined) return structuredClone(f.default)
  switch (f.type) {
    case 'int': case 'float': return 0
    case 'bool': return false
    case 'list': case 'multiselect': return []
    case 'map': return {}
    case 'enum': return f.options?.[0] ?? ''
    case 'json': return null
    default: return ''
  }
}
