// Demo mode only (`npm run build:demo`): a fake server that lives in the page,
// so the real dashboard can be clicked through with sample data and no backend.
// It answers /ui/api/* like `ayar serve` does and fakes the /ui/events stream.
// None of this is in the normal build.
import seedData from './seed.json'

type Json = any
interface F {
  key: string; type: string; default?: Json; required?: boolean; readonly?: boolean
  min_len?: number; max_len?: number; pattern?: string
  min?: number | string; max?: number | string; options?: string[]
  item?: string; max_items?: number
}
interface Change { id: number; rev: number; scope?: string; key: string; old: Json; new: Json; actor: string; note?: string; at: number }
interface Instance { instance: string; sdk: string; connected_at: string; acked_rev: number }
interface App {
  app: { slug: string; name: string; schema_hash: string; rev: number; created_at: number; has_key: boolean }
  schema: Json | null
  values: Record<string, Json>
  secrets: Record<string, string>
  history: Change[]
  instances: Instance[]
  offlineSince: number
  scopes: Map<string, ScopeRow>
  overrides: Record<string, Record<string, Json>>
  runs: Run[]
  alerts: Rule[]
  events: AlertEv[]
}
interface ScopeRow { id: string; name: string; added_by: string; created_at: number; seen_at: number }
interface RunResult { instance: string; ok: boolean; message?: string; output?: string; at: number }
interface Run {
  id: number; action: string; label: string; scope?: string; params: Record<string, Json>; actor: string
  status: string; message?: string; results: RunResult[]; started_at: number; finished_at?: number
}
interface Rule {
  id: number; name: string; kind: 'metric' | 'offline'; metric: string; agg: string; op: string; threshold: number
  for_secs: number; channels: number[]; enabled: boolean; state: 'ok' | 'firing'; state_since: string
  last_value: number | null; last_eval: string; created_by: string; created_at: string
}
interface AlertEv { id: number; rule_id: number; rule_name: string; state: string; value: number | null; message: string; sent: boolean; at: string }
interface Chan { id: number; name: string; kind: string; url: string; created_at: string }

const PASSWORD = 'demo1234'
const PUBLIC_URL = 'https://settings.example.com'
let nextId = 1000

// ---- users: manti is an admin, alex and sam have access to some apps ----
type Level = 'view' | 'edit' | 'manage'
interface DemoUser { id: number; username: string; role: 'admin' | 'user'; created_at: number; password: string; access: Record<string, Level> }
const users: DemoUser[] = [
  { id: 1, username: 'manti', role: 'admin', created_at: Math.floor(Date.now() / 1000) - 9 * 86400, password: PASSWORD, access: {} },
  { id: 2, username: 'alex', role: 'user', created_at: Math.floor(Date.now() / 1000) - 5 * 86400, password: PASSWORD, access: { 'discord-bot': 'edit' } },
  { id: 3, username: 'sam', role: 'user', created_at: Math.floor(Date.now() / 1000) - 2 * 86400, password: PASSWORD, access: { 'vps-hetzner': 'view', 'homelab-ups': 'view' } },
]
let me: DemoUser | null = null
const USER = () => me?.username ?? 'manti'
const rank: Record<string, number> = { view: 1, edit: 2, manage: 3 }
const level = (u: DemoUser, slug: string): string => (u.role === 'admin' ? 'manage' : u.access[slug] ?? '')
const passkeys: Record<number, { id: string; name: string; created_at: number; last_used_at: number }[]> = {
  1: [{ id: 'pk-demo-1', name: 'MacBook', created_at: Math.floor(Date.now() / 1000) - 6 * 86400, last_used_at: Math.floor(Date.now() / 1000) - 3 * 3600 }],
}
const tokens: Record<number, { id: number; name: string; created_at: number; last_used_at: number }[]> = {
  1: [{ id: 1, name: 'deploy script', created_at: Math.floor(Date.now() / 1000) - 4 * 86400, last_used_at: Math.floor(Date.now() / 1000) - 26 * 60 }],
}

// ---- sample data, with times spread over the last few days ----
const now = () => Math.floor(Date.now() / 1000)
const apps = new Map<string, App>()
{
  const seed = seedData as Json
  let offset = 0
  for (const [slug, s] of Object.entries<Json>(seed.apps)) {
    const secrets: Record<string, string> = {}
    for (const k of s.secrets_set ?? []) secrets[k] = 'https://example.invalid/hook'
    const history: Change[] = s.history.map((c: Change, i: number) => ({ ...c, at: now() - (i + 1) * 3700 - offset }))
    offset += 86400
    const iso = (ago: number) => new Date((now() - ago) * 1000).toISOString()
    apps.set(slug, {
      app: { ...s.app, created_at: now() - 4 * 86400 - offset },
      schema: s.schema, values: s.values, secrets, history,
      offlineSince: Date.now() - 3 * 3600e3,
      scopes: new Map((s.scopes ?? []).map((x: Json) => [x.id, {
        id: x.id, name: x.name, added_by: x.added_by ?? '', created_at: now() - 20 * 86400,
        seen_at: x.seen_ago ? now() - x.seen_ago : 0,
      }])),
      overrides: s.overrides ?? {},
      runs: (s.runs ?? []).map((r: Json) => {
        const { ago, took, ...run } = r
        return { ...run, started_at: now() - ago, finished_at: now() - ago + took,
          results: run.results.map((x: RunResult) => ({ ...x, at: now() - ago + took })) }
      }),
      alerts: (s.alerts ?? []).map((r: Json) => ({ ...r, state: 'ok', state_since: iso(10 * 86400), last_value: null, last_eval: '', created_at: iso(10 * 86400) })),
      events: (s.alert_events ?? []).map((e: Json) => {
        const { ago, ...ev } = e
        return { ...ev, at: iso(ago) }
      }),
      instances: slug === 'discord-bot'
        ? [{ instance: 'shard-0', sdk: 'go/0.1.0', connected_at: new Date(Date.now() - 2 * 3600e3).toISOString(), acked_rev: s.app.rev },
           { instance: 'shard-1', sdk: 'go/0.1.0', connected_at: new Date(Date.now() - 47 * 60e3).toISOString(), acked_rev: s.app.rev }]
        : [],
    })
  }
}

const channels: Chan[] = ((seedData as Json).channels ?? []).map((c: Json) => {
  const { ago, ...ch } = c
  return { ...ch, created_at: new Date((now() - ago) * 1000).toISOString() }
})

// ---- validation, as in internal/schema ----
const durRe = /^(\d+(?:\.\d+)?(?:ns|us|µs|ms|s|m|h))+$/
const unit: Record<string, number> = { ns: 1e-6, us: 1e-3, 'µs': 1e-3, ms: 1, s: 1e3, m: 60e3, h: 3600e3 }
function parseDur(s: string): number | null {
  if (s === '0') return 0
  if (!durRe.test(s)) return null
  let ms = 0
  for (const m of s.matchAll(/(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g)) ms += parseFloat(m[1]) * unit[m[2]]
  return ms
}
function fmtDur(ms: number): string {
  if (ms === 0) return '0s'
  if (ms < 1000) return `${ms}ms`
  const h = Math.floor(ms / 3600e3), m = Math.floor((ms % 3600e3) / 60e3), s = (ms % 60e3) / 1000
  if (h) return `${h}h${m}m${s}s`
  if (m) return `${m}m${s}s`
  return `${s}s`
}
function check(f: F, v: Json, isItem = false): Json {
  if (!isItem && (v === null || v === undefined)) return f.type === 'json' ? null : clone(f.default ?? zero(f))
  switch (f.type) {
    case 'string': case 'text': case 'secret': {
      if (typeof v !== 'string') throw 'must be text'
      if (f.required && v === '') throw 'is required'
      const n = [...v].length
      if (f.min_len != null && n < f.min_len && !(v === '' && !f.required)) throw `must be at least ${f.min_len} characters`
      if (f.max_len != null && n > f.max_len) throw `must be at most ${f.max_len} characters`
      if (f.pattern && v !== '' && !new RegExp(f.pattern).test(v)) throw `must match ${f.pattern}`
      return v
    }
    case 'int': case 'float': {
      if (typeof v !== 'number' || !isFinite(v)) throw 'must be a number'
      if (f.type === 'int' && !Number.isInteger(v)) throw 'must be a whole number'
      if (f.min != null && v < +f.min) throw `must be at least ${f.min}`
      if (f.max != null && v > +f.max) throw `must be at most ${f.max}`
      return v
    }
    case 'bool':
      if (typeof v !== 'boolean') throw 'must be true or false'
      return v
    case 'enum':
      if (typeof v !== 'string') throw 'must be text'
      if (!f.options?.includes(v)) throw `must be one of ${f.options?.join(', ')}`
      return v
    case 'duration': {
      const d = typeof v === 'string' ? parseDur(v) : null
      if (d === null) throw 'must be a duration like "30s" or "5m"'
      if (f.min != null && d < (parseDur(String(f.min)) ?? 0)) throw `must be at least ${f.min}`
      if (f.max != null && d > (parseDur(String(f.max)) ?? Infinity)) throw `must be at most ${f.max}`
      return fmtDur(d)
    }
    case 'list': {
      if (!Array.isArray(v)) throw 'must be a list'
      if (f.max_items != null && v.length > f.max_items) throw `must have at most ${f.max_items} items`
      const item: F = { ...f, type: f.item ?? 'string', required: false }
      return v.map((x, i) => {
        try { return check(item, x, true) } catch (e) { throw `item ${i + 1} ${e}` }
      })
    }
    case 'json':
      return clone(v)
    case 'color': {
      if (typeof v !== 'string') throw 'must be text'
      if (v === '' && !f.required) return v
      let c = v.trim().toLowerCase()
      if (/^#[0-9a-f]{3}$/.test(c)) c = '#' + [...c.slice(1)].map((x) => x + x).join('')
      if (!/^#[0-9a-f]{6}$/.test(c)) throw 'must be a color like #5865f2'
      return c
    }
    case 'url': case 'email': case 'time': case 'date': {
      if (typeof v !== 'string') throw 'must be text'
      if (v === '') { if (f.required) throw 'is required'; return v }
      if (f.type === 'url' && !/^https?:\/\/[^\s/]+/.test(v)) throw 'must be an http or https URL'
      if (f.type === 'email' && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v)) throw 'must be an email address'
      if (f.type === 'time' && !/^([01]\d|2[0-3]):[0-5]\d$/.test(v)) throw 'must be a time like 03:30'
      if (f.type === 'date' && !/^\d{4}-\d{2}-\d{2}$/.test(v)) throw 'must be a date like 2026-12-31'
      return v
    }
    case 'multiselect': {
      if (!Array.isArray(v)) throw 'must be a list'
      for (const x of v) if (!f.options?.includes(x)) throw `${x} is not an option`
      if (f.required && !v.length) throw 'pick at least one'
      if (f.max_items != null && v.length > f.max_items) throw `pick at most ${f.max_items}`
      return (f.options ?? []).filter((o) => v.includes(o))
    }
    case 'map': {
      if (!v || typeof v !== 'object' || Array.isArray(v)) throw 'must be a map'
      const item: F = { ...f, type: f.item ?? 'string', required: false }
      const out: Record<string, Json> = {}
      for (const [k, x] of Object.entries(v)) {
        if (!/^[A-Za-z0-9 _.:-]{1,64}$/.test(k)) throw `key "${k}" is not allowed`
        try { out[k] = check(item, x, true) } catch (e) { throw `${k}: ${e}` }
      }
      return out
    }
  }
  throw `unknown type ${f.type}`
}
function zero(f: F): Json {
  switch (f.type) {
    case 'int': case 'float': return f.min != null && +f.min > 0 ? +f.min : 0
    case 'bool': return false
    case 'list': case 'multiselect': return []
    case 'map': return {}
    case 'enum': return f.options?.[0] ?? ''
    case 'duration': return f.min ?? '0s'
    case 'json': return null
    default: return ''
  }
}
const clone = (v: Json) => (v === undefined ? undefined : JSON.parse(JSON.stringify(v)))
const same = (a: Json, b: Json) => JSON.stringify(a) === JSON.stringify(b)
const fields = (schema: Json): F[] => (schema?.sections ?? []).flatMap((s: Json) => s.fields ?? [])
const field = (a: App, key: string) => fields(a.schema).find((f) => f.key === key)
const types = ['string', 'text', 'int', 'float', 'bool', 'enum', 'list', 'duration', 'secret', 'json',
  'color', 'url', 'email', 'time', 'date', 'multiselect', 'map']

function parseSchema(text: string): Json {
  let s: Json
  try { s = JSON.parse(text) } catch (e) { throw `schema: ${(e as Error).message}` }
  if (!s || !Array.isArray(s.sections)) throw 'schema: "sections" must be a list'
  const keys = new Set<string>(), ids = new Set<string>()
  for (const sec of s.sections) {
    if (!sec.id) throw 'schema: every section needs an id'
    if (ids.has(sec.id)) throw `schema: duplicate section id "${sec.id}"`
    ids.add(sec.id)
    for (const f of sec.fields ?? []) {
      if (!/^[a-z][a-z0-9_.]*$/.test(f.key ?? '')) throw `schema: field key "${f.key}" must be lowercase letters, digits, _ or .`
      if (!types.includes(f.type)) throw `schema: field "${f.key}": unknown type "${f.type}"`
      if ((f.type === 'enum' || f.type === 'multiselect') && !f.options?.length) throw `schema: field "${f.key}": enum needs options`
      if (keys.has(f.key)) throw `schema: duplicate key "${f.key}"`
      keys.add(f.key)
      if (f.default !== undefined) {
        try { f.default = check(f, f.default) } catch (e) { throw `schema: field "${f.key}": default: ${e}` }
      }
    }
  }
  return s
}
function hash(text: string) {
  let h = 2166136261
  for (let i = 0; i < text.length; i++) h = Math.imul(h ^ text.charCodeAt(i), 16777619)
  return (h >>> 0).toString(16).padStart(8, '0') + 'a3c1d2e0'
}

// ---- the event stream ----
const sources = new Set<FakeEventSource>()
function emit(e: Json) {
  const data = JSON.stringify(e)
  setTimeout(() => sources.forEach((s) => s.onmessage?.({ data } as MessageEvent)), 30)
}
class FakeEventSource {
  onmessage: ((m: MessageEvent) => void) | null = null
  onerror: (() => void) | null = null
  onopen: (() => void) | null = null
  constructor(_url: string) {
    sources.add(this)
    setTimeout(() => this.onopen?.(), 10)
  }
  close() { sources.delete(this) }
}
;(window as any).EventSource = FakeEventSource

// Apply edits like core.Service.Save: skip unchanged, bump rev, log, fan out.
function apply(a: App, edits: Record<string, Json>, actor: string, notes: Record<string, string> = {}) {
  const changed: [string, Json, Json][] = []
  for (const [k, v] of Object.entries(edits)) {
    const f = field(a, k)
    const old = f?.type === 'secret' ? (a.secrets[k] ?? '') : a.values[k]
    if (same(old, v)) continue
    changed.push([k, old, v])
  }
  if (!changed.length) return a.app.rev
  const rev = ++a.app.rev
  const items: Json[] = []
  for (const [k, old, v] of changed) {
    const secret = field(a, k)?.type === 'secret'
    if (secret) {
      if (v === '') delete a.secrets[k]
      else a.secrets[k] = v
    } else a.values[k] = v
    const mask = (x: Json) => (secret && x !== '' && x != null ? '••••••' : x)
    a.history.unshift({ id: ++nextId, rev, key: k, old: mask(old), new: mask(v), actor, note: notes[k], at: now() })
    items.push({ key: k, value: secret ? null : v })
  }
  emit({ type: 'change', app: a.app.slug, data: { rev, items, by: actor } })
  // Connected instances apply the change and ack it a moment later.
  if (a.instances.length) {
    setTimeout(() => {
      a.instances.forEach((i) => (i.acked_rev = rev))
      emit({ type: 'presence', app: a.app.slug, data: { instances: a.instances.length } })
    }, 400)
  }
  return rev
}

// ---- the API ----
class HttpError {
  constructor(public status: number, public body: Json) {}
}
const fail = (status: number, error: string, extra: Json = {}) => new HttpError(status, { error, ...extra })
const key = (slug: string) =>
  `ayk_${slug}_` + Array.from(crypto.getRandomValues(new Uint8Array(32)), (b) => 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_'[b & 63]).join('')

function getApp(slug: string) {
  const a = apps.get(slug)
  if (!a || !me || !level(me, slug)) throw fail(404, 'not found')
  return a
}
function view(a: App) {
  return { ...a.app, online: a.instances.length, has_schema: !!a.schema, access: me ? level(me, a.app.slug) : undefined }
}
const meBody = (u: DemoUser) => ({ user: u.username, id: u.id, role: u.role, csrf: 'demo', public_url: PUBLIC_URL })
const userView = (u: DemoUser) => ({
  id: u.id, username: u.username, role: u.role, created_at: u.created_at,
  access: u.role === 'admin' ? {} : u.access, passkeys: passkeys[u.id]?.length ?? 0,
})
const needAdmin = () => { if (me?.role !== 'admin') throw fail(403, 'admins only') }
const realServer = 'Passkeys need the real server. This demo runs in your browser with no WebAuthn backend.'

// ---- synthetic stats: smooth, repeatable numbers for each series ----
const series: Record<string, Record<string, (t: number) => number>> = {
  'discord-bot': {
    guilds: (t) => Math.round(38 + (t - Date.now()) / 86400e3 * 0.6 + 47),
    'commands.run': (t) => Math.max(0, 6 + 5 * daily(t, 0.2) + 3 * wave(t, 1)),
    'latency.ms': (t) => 42 + 8 * wave(t, 2) + 14 * Math.max(0, wave(t, 7)) ** 6,
    'mem.mb': (t) => 182 + 30 * daily(t, 0.5) + 6 * wave(t, 3),
    'voice.players': (t) => Math.max(0, 5 + 5 * daily(t, 0.1) + 1.5 * wave(t, 4)),
    'voice.queue': (t) => Math.max(0, 14 + 12 * daily(t, 0.15) + 4 * wave(t, 5)),
  },
  'vps-hetzner': {
    'cpu.percent': (t) => clamp(18 + 12 * daily(t, 0.3) + 7 * wave(t, 6) + 45 * Math.max(0, wave(t, 11)) ** 12, 1, 100),
    'disk.percent': (t) => 61 + (t - Date.now() + 7 * 86400e3) / (7 * 86400e3) * 3.4,
    'mem.used_mb': (t) => 1450 + 260 * daily(t, 0.4) + 60 * wave(t, 8),
    'net.in_kbps': (t) => Math.max(0, 320 + 240 * daily(t, 0.25) + 90 * wave(t, 9)),
    'net.out_kbps': (t) => Math.max(0, 140 + 110 * daily(t, 0.3) + 40 * wave(t, 10)),
    load1: (t) => Math.max(0.05, 0.5 + 0.35 * daily(t, 0.3) + 0.15 * wave(t, 12)),
  },
  'homelab-ups': {
    'battery.percent': (t) => clamp(99.5 - 30 * Math.max(0, wave(t, 13)) ** 20, 0, 100),
    'load.watts': (t) => 118 + 22 * daily(t, 0.6) + 6 * wave(t, 14),
  },
}
function clamp(v: number, lo: number, hi: number) { return Math.min(hi, Math.max(lo, v)) }
// daily: a gentle day/night cycle; wave: a few mixed sines so lines look alive.
function daily(t: number, phase: number) { return Math.sin((t / 86400e3 + phase) * 2 * Math.PI) }
function wave(t: number, seed: number) {
  const m = t / 60e3
  return (Math.sin(m / (7 + seed) + seed) + 0.6 * Math.sin(m / (2.3 + seed / 3) + seed * 2) + 0.35 * Math.sin(m / 0.9 + seed * 5)) / 1.95
}
const SAMPLE = 10e3 // the fake apps report every 10s
const historyStart = Date.now() - 8 * 86400e3

function query(slug: string, name: string, agg: string, from: number, to: number, step: number) {
  const f = series[slug]?.[name]
  const out: { ts: number; v: number }[] = []
  if (!f) return out
  for (let b = from; b < to; b += step) {
    const end = Math.min(b + step, Date.now())
    if (end <= historyStart || end <= b) continue
    const n = Math.max(1, Math.min(6, Math.round((end - b) / SAMPLE)))
    const vals = Array.from({ length: n }, (_, i) => f(b + ((i + 0.5) * (end - b)) / n))
    const avg = vals.reduce((x, y) => x + y, 0) / n
    const samples = Math.max(1, Math.round((end - b) / SAMPLE))
    const v = agg === 'min' ? Math.min(...vals) : agg === 'max' ? Math.max(...vals) : agg === 'last' ? vals[n - 1]
      : agg === 'sum' ? avg * samples : agg === 'count' ? samples : agg === 'rate' ? (avg * samples) / (step / 1000) : avg
    out.push({ ts: b, v: Math.round(v * 1000) / 1000 })
  }
  return out
}
function parseRange(r: string) {
  const m = r.match(/^(\d+)(m|h|d)$/)
  if (!m) throw fail(400, 'range must look like 15m, 1h, 6h, 24h or 7d')
  return +m[1] * { m: 60e3, h: 3600e3, d: 86400e3 }[m[2] as 'm' | 'h' | 'd']
}
// Charts update live while the page is open.
setInterval(() => {
  for (const slug of Object.keys(series)) if (apps.has(slug)) emit({ type: 'metrics', app: slug })
}, 5000)

function route(method: string, path: string, body: string | undefined): Json {
  const url = new URL(path, location.href)
  const p = url.pathname.replace(/^\/ui\/api/, '')
  const json = () => {
    try { return body ? JSON.parse(body) : {} } catch { throw fail(400, 'invalid JSON') }
  }
  if (method === 'POST' && p === '/login') {
    const { username, password } = json()
    const u = users.find((x) => x.username === username)
    if (!u || u.password !== password) throw fail(401, 'wrong username or password')
    me = u
    return meBody(u)
  }
  if (method === 'POST' && p === '/passkey/begin') throw fail(400, realServer)
  if (!me) throw fail(401, 'not logged in')
  if (method === 'POST' && p === '/logout') { me = null; return { ok: true } }
  if (method === 'GET' && p === '/me') return meBody(me)

  // ---- account ----
  if (method === 'POST' && p === '/me/password') {
    const { current, new: next } = json()
    if (current !== me.password) throw fail(403, 'current password is wrong')
    if (String(next ?? '').length < 8) throw fail(400, 'new password must be at least 8 characters')
    me.password = next
    return meBody(me)
  }
  if (method === 'GET' && p === '/me/passkeys') return passkeys[me.id] ?? []
  if (method === 'POST' && p === '/me/passkeys/begin') throw fail(400, realServer)
  const pk = p.match(/^\/me\/passkeys\/(.+)$/)
  if (method === 'DELETE' && pk) {
    passkeys[me.id] = (passkeys[me.id] ?? []).filter((x) => x.id !== decodeURIComponent(pk[1]))
    emit({ type: 'users' })
    return { ok: true }
  }
  if (method === 'GET' && p === '/me/tokens') return tokens[me.id] ?? []
  if (method === 'POST' && p === '/me/tokens') {
    const id = ++nextId
    ;(tokens[me.id] ??= []).unshift({ id, name: String(json().name || 'token').slice(0, 64), created_at: now(), last_used_at: 0 })
    return { id, token: 'ayu_' + key('x').slice(6) }
  }
  const tk = p.match(/^\/me\/tokens\/(\d+)$/)
  if (method === 'DELETE' && tk) {
    tokens[me.id] = (tokens[me.id] ?? []).filter((x) => x.id !== +tk[1])
    return { ok: true }
  }

  // ---- users (admins) ----
  if (p === '/users' || p.startsWith('/users/')) {
    needAdmin()
    if (method === 'GET' && p === '/users') return users.map(userView)
    const checkAccess = (acc: Record<string, string>) => {
      for (const [slug, l] of Object.entries(acc ?? {})) {
        if (!rank[l]) throw fail(400, 'access level must be view, edit, manage or empty')
        if (!apps.has(slug)) throw fail(400, 'unknown app ' + slug)
      }
    }
    if (method === 'POST' && p === '/users') {
      const req = json()
      const name = String(req.username ?? '').trim()
      if (!/^\S{1,64}$/.test(name)) throw fail(400, 'username must be 1-64 characters without spaces')
      if (users.some((u) => u.username === name)) throw fail(409, 'a user with this name already exists')
      if (String(req.password ?? '').length < 8) throw fail(400, 'password must be at least 8 characters')
      checkAccess(req.access)
      const u: DemoUser = { id: ++nextId, username: name, role: req.role === 'admin' ? 'admin' : 'user', created_at: now(), password: req.password, access: req.access ?? {} }
      users.push(u)
      emit({ type: 'users' })
      return { id: u.id }
    }
    const um = p.match(/^\/users\/(\d+)(\/access)?$/)
    const target = um && users.find((u) => u.id === +um[1])
    if (!target) throw fail(404, 'not found')
    const admins = users.filter((u) => u.role === 'admin').length
    if (method === 'PATCH' && !um![2]) {
      const req = json()
      if (req.role && req.role !== target.role) {
        if (target.role === 'admin' && admins < 2) throw fail(409, 'this is the last admin; make someone else admin first')
        target.role = req.role === 'admin' ? 'admin' : 'user'
      }
      if (req.password != null) {
        if (String(req.password).length < 8) throw fail(400, 'password must be at least 8 characters')
        target.password = req.password
      }
      emit({ type: 'users' })
      return { ok: true }
    }
    if (method === 'DELETE' && !um![2]) {
      if (target.id === me.id) throw fail(409, "you can't delete yourself")
      if (target.role === 'admin' && admins < 2) throw fail(409, 'this is the last admin')
      users.splice(users.indexOf(target), 1)
      emit({ type: 'users' })
      return { ok: true }
    }
    if (method === 'PUT' && um![2]) {
      const acc = json()
      checkAccess(acc)
      target.access = acc
      emit({ type: 'users' })
      return { ok: true }
    }
    throw fail(404, 'not found')
  }

  // ---- notification channels (names for everyone, details for admins) and backups ----
  if (method === 'GET' && p === '/channels') return channels.map(({ id, name, kind }) => ({ id, name, kind }))
  if (p.startsWith('/admin/')) {
    needAdmin()
    return adminRoute(method, p, json)
  }

  // ---- apps ----
  if (method === 'GET' && p === '/apps') return [...apps.values()].filter((a) => level(me!, a.app.slug)).map(view).sort((x, y) => x.slug.localeCompare(y.slug))
  if (method === 'POST' && p === '/apps') {
    needAdmin()
    const req = json()
    const slug = String(req.slug ?? '').trim()
    if (!/^[a-z][a-z0-9_-]{0,63}$/.test(slug)) throw fail(400, 'id must start with a letter and use only lowercase letters, digits, - or _')
    if (apps.has(slug)) throw fail(409, 'an app with this id already exists')
    let schema = null
    if (req.schema != null) {
      try { schema = parseSchema(JSON.stringify(req.schema)) } catch (e) { throw fail(400, String(e)) }
    }
    const a: App = {
      app: { slug, name: String(req.name ?? '').trim() || slug, schema_hash: '', rev: 0, created_at: now(), has_key: true },
      schema: null, values: {}, secrets: {}, history: [], instances: [],
      offlineSince: Date.now(), scopes: new Map(), overrides: {}, runs: [], alerts: [], events: [],
    }
    apps.set(slug, a)
    if (schema) setSchema(a, schema, USER())
    emit({ type: 'apps' })
    return { slug, key: key(slug) }
  }
  const m = p.match(/^\/apps\/([^/]+)(\/.*)?$/)
  if (!m) throw fail(404, 'not found')
  const a = getApp(decodeURIComponent(m[1]))
  const lvl = rank[level(me, a.app.slug)]
  const need = (l: Level) => { if (lvl < rank[l]) throw fail(403, `you need ${l} access to this app`) }
  const rest = m[2] ?? ''
  if (method === 'GET' && rest === '') {
    const values: Record<string, Json> = {}
    for (const f of fields(a.schema)) values[f.key] = f.type === 'secret' ? null : a.values[f.key]
    return { app: a.app, schema: a.schema, values, secrets_set: Object.keys(a.secrets), rev: a.app.rev, instances: a.instances, access: level(me, a.app.slug) }
  }
  if (method === 'GET' && rest === '/metrics') {
    const names = Object.keys(series[a.app.slug] ?? {})
    return {
      series: names.map((n) => {
        const t = Date.now()
        return { name: n, last: Math.round(series[a.app.slug][n](t) * 100) / 100, last_ts: t - 3000, count: Math.floor((t - historyStart) / SAMPLE) }
      }),
      panels: a.schema?.dashboard?.panels ?? null,
      retention_days: 30,
    }
  }
  if (method === 'GET' && rest === '/metrics/query') {
    const q = url.searchParams
    const to = Date.now()
    const from0 = to - parseRange(q.get('range') ?? '1h')
    const points = Math.min(500, +(q.get('points') ?? 120) || 120)
    const step = Math.max(1000, Math.floor((to - from0) / points))
    const from = Math.floor(from0 / step) * step
    const agg = q.get('agg') || 'avg'
    return { name: q.get('name'), agg, from, to, step, buckets: query(a.app.slug, q.get('name') ?? '', agg, from, to, step) }
  }
  if (method === 'DELETE' && rest === '') {
    need('manage')
    apps.delete(a.app.slug)
    emit({ type: 'apps' })
    return { ok: true }
  }
  if (method === 'POST' && rest === '/key') {
    need('manage')
    // Rotating the key disconnects every instance that used the old one.
    a.instances = []
    a.offlineSince = Date.now()
    emit({ type: 'presence', app: a.app.slug, data: { instances: 0 } })
    return { key: key(a.app.slug) }
  }
  if (method === 'PUT' && rest === '/schema') {
    need('manage')
    let s
    try { s = parseSchema(body ?? '') } catch (e) { throw fail(400, String(e)) }
    return { changed: setSchema(a, s, USER()) }
  }
  if (method === 'PATCH' && rest === '/values') {
    need('edit')
    if (!a.schema) throw fail(409, 'app has no schema yet')
    const vals = json().values ?? {}
    const errors: Record<string, string> = {}
    const clean: Record<string, Json> = {}
    for (const [k, v] of Object.entries(vals)) {
      const f = field(a, k)
      if (!f) { errors[k] = 'unknown setting'; continue }
      if (f.readonly) { errors[k] = 'only the app can change this'; continue }
      try { clean[k] = check(f, v) } catch (e) { errors[k] = String(e) }
    }
    if (Object.keys(errors).length) throw fail(422, 'some values are not valid', { errors })
    return { rev: apply(a, clean, USER()) }
  }
  if (method === 'GET' && rest === '/history') {
    const before = +(url.searchParams.get('before') ?? 0)
    const limit = Math.min(+(url.searchParams.get('limit') ?? 50) || 50, 200)
    return a.history.filter((c) => !before || c.id < before).slice(0, limit)
  }
  const rv = rest.match(/^\/history\/(\d+)\/revert$/)
  if (method === 'POST' && rv) {
    need('edit')
    const c = a.history.find((x) => x.id === +rv[1])
    if (!c) throw fail(404, 'not found')
    if (c.old === '••••••') throw fail(400, 'secret values cannot be reverted from the history')
    const f = field(a, c.key)
    if (!f) throw fail(400, 'that setting is no longer in the schema')
    if (c.scope) return { rev: applyScope(a, c.scope, { [c.key]: clone(c.old ?? null) }, USER(), { [c.key]: `revert of change ${c.id}` }) }
    return { rev: apply(a, { [c.key]: clone(c.old) }, USER(), { [c.key]: `revert of change ${c.id}` }) }
  }
  if (rest === '/scopes' || rest.startsWith('/scopes/')) {
    const out = scopesRoute(a, method, rest, json, need)
    if (out !== undefined) return out
  }
  if (rest === '/alerts' || rest.startsWith('/alerts/')) {
    const out = alertsRoute(a, method, rest, url, json, need)
    if (out !== undefined) return out
  }
  if (method === 'GET' && rest === '/runs') return a.runs.slice(0, Math.min(+(url.searchParams.get('limit') ?? 50) || 50, 200))
  const ac = rest.match(/^\/actions\/([^/]+)$/)
  if (method === 'POST' && ac) {
    need('edit')
    return actionRoute(a, decodeURIComponent(ac[1]), json(), lvl)
  }
  throw fail(404, 'not found')
}

function setSchema(a: App, s: Json, actor: string) {
  const text = JSON.stringify(s)
  const h = hash(text)
  if (h === a.app.schema_hash) return false
  a.schema = s
  a.app.schema_hash = h
  const set: Record<string, Json> = {}, notes: Record<string, string> = {}
  for (const f of fields(s)) {
    if (f.type === 'secret') continue
    if (!(f.key in a.values)) { set[f.key] = clone(f.default ?? zero(f)); notes[f.key] = 'new setting, default applied'; continue }
    try { check(f, a.values[f.key]) } catch (e) {
      set[f.key] = clone(f.default ?? zero(f)); notes[f.key] = `stored value no longer valid (${e}), reset to default`
    }
  }
  apply(a, set, actor, notes)
  emit({ type: 'schema', app: a.app.slug })
  return true
}

// ---- scopes: per-server / per-host overrides, as in core.SaveScope ----
const scopeIdRe = /^[A-Za-z0-9_.:@-]{1,128}$/
const isScoped = (a: App, key: string) =>
  (a.schema?.sections ?? []).some((s: Json) => (s.fields ?? []).some((f: Json) => f.key === key && (f.scoped || s.scoped)))
const scopeLabel = (a: App) => String(a.schema?.scope?.label ?? 'scope').toLowerCase()

function upsertScope(a: App, id: string, name: string, actor: string, fromApp = false) {
  const cur = a.scopes.get(id)
  if (cur) {
    if (name) cur.name = name
    if (fromApp) cur.seen_at = now()
  } else a.scopes.set(id, { id, name, added_by: fromApp ? '' : actor, created_at: now(), seen_at: fromApp ? now() : 0 })
}

function scopeView(a: App, id: string) {
  const row = a.scopes.get(id) ?? { id, name: '', added_by: '', created_at: 0, seen_at: 0 }
  const vals = a.overrides[id] ?? {}
  const values: Record<string, Json> = {}, secrets_set: string[] = []
  for (const [k, v] of Object.entries(vals)) {
    if (field(a, k)?.type === 'secret') {
      if (v !== '') secrets_set.push(k)
      values[k] = null
    } else values[k] = v
  }
  return { ...row, overrides: Object.keys(vals).length, values, secrets_set: secrets_set.sort() }
}
const scopeIds = (a: App) => [...new Set([...a.scopes.keys(), ...Object.keys(a.overrides)])]

// Overrides for one scope; null removes one. Logged and sent like global changes.
function applyScope(a: App, scope: string, edits: Record<string, Json>, actor: string, notes: Record<string, string> = {}) {
  const cur = (a.overrides[scope] ??= {})
  const changed: [string, Json, Json][] = []
  for (const [k, v] of Object.entries(edits)) {
    const old = k in cur ? cur[k] : null
    if (same(old, v)) continue
    changed.push([k, old, v])
  }
  if (!changed.length) return a.app.rev
  const rev = ++a.app.rev
  const items: Json[] = []
  for (const [k, old, v] of changed) {
    if (v === null) delete cur[k]
    else cur[k] = v
    const secret = field(a, k)?.type === 'secret'
    const mask = (x: Json) => (secret && x !== '' && x != null ? '••••••' : x)
    a.history.unshift({ id: ++nextId, rev, scope, key: k, old: mask(old), new: mask(v), actor, note: notes[k], at: now() })
    items.push({ scope, key: k, value: secret ? null : v })
  }
  if (!Object.keys(cur).length) delete a.overrides[scope]
  emit({ type: 'change', app: a.app.slug, data: { rev, items, by: actor } })
  emit({ type: 'scopes', app: a.app.slug })
  return rev
}

function checkOverrides(a: App, vals: Record<string, Json>) {
  const errors: Record<string, string> = {}, clean: Record<string, Json> = {}
  for (const [k, v] of Object.entries(vals ?? {})) {
    const f = field(a, k)
    if (!f) { errors[k] = 'unknown setting'; continue }
    if (!isScoped(a, k)) { errors[k] = `can't be set per ${scopeLabel(a)}`; continue }
    if (f.readonly) { errors[k] = 'only the app can change this'; continue }
    if (v === null) { clean[k] = null; continue }
    try { clean[k] = check(f, v) } catch (e) { errors[k] = String(e) }
  }
  if (Object.keys(errors).length) throw fail(422, 'some values are not valid', { errors })
  return clean
}

// ---- actions: the fake instances answer after about a second ----
let nextRun = 100
function fakeAnswer(a: App, act: Json, run: Run, instance: string): { ok: boolean; message: string; output: string } {
  const where = run.scope ? (a.scopes.get(run.scope)?.name || run.scope) : ''
  const p = run.params
  switch (act.id) {
    case 'reload-commands':
      return { ok: true, message: '24 commands registered', output: `registered 24 global commands on ${instance}\ntook ${300 + Math.floor(Math.random() * 200)} ms` }
    case 'announce':
      return { ok: true, message: `Posted in #${p.channel}`,
        output: `guild: ${where}\nchannel: #${p.channel}\nmessage: 13${Math.floor(Math.random() * 1e15)}\nping: ${p.ping === 'nobody' ? 'none' : '@' + p.ping}\nlength: ${[...String(p.message)].length} characters` }
    case 'clear-queues':
      return { ok: true, message: 'Cleared 3 queues (41 tracks)', output: 'Retro Gaming Hub: 27 tracks, stopped\nNight Owls: 9 tracks, stopped\nStudy Group: 5 tracks\nother servers: nothing playing' }
    case 'leave-server':
      return { ok: true, message: `Left ${where}`, output: `left guild ${run.scope} (${where})` }
    case 'restart-service':
      return { ok: true, message: `${p.service} ${p.graceful ? 'reloaded' : 'restarted'}`, output: `$ systemctl ${p.graceful ? 'reload' : 'restart'} ${p.service}\n${p.service}.service: active (running)` }
    default:
      return { ok: true, message: 'done', output: '' }
  }
}

function runAction(a: App, act: Json, scope: string, params: Record<string, Json>, actor: string) {
  if (!a.instances.length) throw fail(409, 'no instance of this app is connected, so nothing can run the action')
  const targets = act.target === 'all' ? a.instances.map((i) => i.instance)
    : [[...a.instances].sort((x, y) => x.connected_at.localeCompare(y.connected_at))[0].instance]
  const run: Run = { id: ++nextRun, action: act.id, label: act.label || act.id, scope: scope || undefined, params, actor, status: 'running', results: [], started_at: now() }
  a.runs.unshift(run)
  emit({ type: 'action', app: a.app.slug, data: run })
  targets.forEach((inst, i) => setTimeout(() => {
    if (run.status !== 'running') return
    run.results.push({ instance: inst, ...fakeAnswer(a, act, run, inst), at: now() })
    if (run.results.length === targets.length) {
      run.status = run.results.every((r) => r.ok) ? 'ok' : 'error'
      if (run.results.length === 1) run.message = run.results[0].message
      run.finished_at = now()
    }
    emit({ type: 'action', app: a.app.slug, data: run })
  }, 900 + i * 350))
  return run
}

function actionRoute(a: App, id: string, body: Json, lvl: number) {
  const act = (a.schema?.actions ?? []).find((x: Json) => x.id === id)
  if (!act) throw fail(404, 'this app has no such action')
  if (lvl < rank[act.access ?? 'edit']) throw fail(403, `you need ${act.access} access to run this`)
  let scope = ''
  if (act.scoped) {
    scope = String(body.scope ?? '')
    if (!scopeIdRe.test(scope)) throw fail(400, `pick which ${scopeLabel(a)} to run it for`)
  }
  const errors: Record<string, string> = {}, params: Record<string, Json> = {}
  for (const k of Object.keys(body.params ?? {})) if (!(act.fields ?? []).some((f: Json) => f.key === k)) errors[k] = 'unknown input'
  for (const f of act.fields ?? []) {
    const v = body.params?.[f.key]
    if (v === undefined || v === null) {
      if (f.required) errors[f.key] = 'is required'
      else params[f.key] = clone(f.default ?? zero(f))
      continue
    }
    try { params[f.key] = check(f, v) } catch (e) { errors[f.key] = String(e) }
  }
  if (Object.keys(errors).length) throw fail(422, 'some values are not valid', { errors })
  return runAction(a, act, scope, params, USER())
}

// ---- alerts, evaluated like the server does every few seconds ----
let nextRule = 100, nextEv = 100
const isoNow = () => new Date().toISOString()
const ops: Record<string, (v: number, t: number) => boolean> = {
  '>': (v, t) => v > t, '>=': (v, t) => v >= t, '<': (v, t) => v < t, '<=': (v, t) => v <= t, '==': (v, t) => v === t,
}
const chanOk = (r: Rule) => r.channels.length > 0 && r.channels.every((id) => channels.some((c) => c.id === id && !/\.invalid\b/.test(c.url)))

function evaluate(a: App, r: Rule, quiet = false) {
  let firing = false, value: number | null = null
  if (r.enabled && r.kind === 'offline') firing = a.instances.length === 0 && Date.now() - a.offlineSince >= (r.for_secs || 120) * 1000
  if (r.kind === 'metric') {
    const f = series[a.app.slug]?.[r.metric]
    if (f) {
      const win = Math.max(r.for_secs, 60) * 1000, t = Date.now()
      const vals: number[] = []
      for (let x = t - win; x <= t; x += SAMPLE) vals.push(f(x))
      const sum = vals.reduce((p, q) => p + q, 0)
      const v = r.agg === 'max' ? Math.max(...vals) : r.agg === 'min' ? Math.min(...vals) : r.agg === 'sum' ? sum : r.agg === 'last' ? vals[vals.length - 1] : sum / vals.length
      value = Math.round(v * 100) / 100
      firing = r.enabled && ops[r.op]?.(value, r.threshold)
    }
  }
  r.last_value = value
  r.last_eval = isoNow()
  if ((r.state === 'firing') === firing) return
  r.state = firing ? 'firing' : 'ok'
  r.state_since = quiet && r.kind === 'offline' && firing ? new Date(a.offlineSince + r.for_secs * 1000).toISOString() : isoNow()
  if (!quiet) {
    const what = r.kind === 'offline' ? `no instance connected for ${Math.round(r.for_secs / 60)}m` : `${r.agg} ${r.metric} is ${value}`
    a.events.unshift({ id: ++nextEv, rule_id: r.id, rule_name: r.name, state: r.state, value, sent: chanOk(r),
      message: firing ? `${r.name}: ${what}${r.kind === 'metric' ? ` (${r.op} ${r.threshold})` : ''}` : `${r.name} is back to normal${r.kind === 'metric' ? `: ${what}` : ''}`, at: isoNow() })
    a.events.splice(200)
  }
  emit({ type: 'alerts', app: a.app.slug, data: r })
}
for (const a of apps.values()) for (const r of a.alerts) evaluate(a, r, true)
setInterval(() => {
  for (const a of apps.values()) for (const r of a.alerts) evaluate(a, r)
}, 15000)

function checkRule(body: Json, r: Partial<Rule>) {
  const out: Partial<Rule> = { ...r }
  if ('name' in body) {
    const n = String(body.name ?? '').trim()
    if (!n || n.length > 100) throw fail(400, 'name must be 1-100 characters')
    out.name = n
  }
  if ('kind' in body) {
    if (body.kind !== 'metric' && body.kind !== 'offline') throw fail(400, 'kind must be "metric" or "offline"')
    out.kind = body.kind
  }
  for (const k of ['metric', 'agg', 'op', 'threshold', 'for_secs', 'channels', 'enabled'] as const) if (k in body) (out as Json)[k] = body[k]
  if (out.kind === 'metric') {
    if (!/^[A-Za-z0-9_.:-]{1,128}$/.test(out.metric ?? '')) throw fail(400, 'metric must be a metric name like cpu.percent')
    out.agg ||= 'avg'
    out.op ||= '>'
    if (!['avg', 'max', 'min', 'sum', 'last'].includes(out.agg)) throw fail(400, 'agg must be avg, max, min, sum or last')
    if (!(out.op in ops)) throw fail(400, 'op must be >, >=, <, <= or ==')
    if (typeof out.threshold !== 'number' || !isFinite(out.threshold)) throw fail(400, 'threshold must be a number')
  } else {
    out.metric = ''
  }
  if (!Number.isInteger(out.for_secs) || out.for_secs! < 0 || out.for_secs! > 7 * 86400) throw fail(400, 'for_secs must be 0 to 604800 seconds')
  if (out.kind === 'offline' && !out.for_secs) out.for_secs = 120
  if (!Array.isArray(out.channels) || out.channels.some((id) => !channels.some((c) => c.id === id))) throw fail(400, 'unknown notification channel')
  if (typeof out.enabled !== 'boolean') throw fail(400, 'enabled must be true or false')
  return out
}

function alertsRoute(a: App, method: string, rest: string, url: URL, json: () => Json, need: (l: Level) => void): Json {
  const base = '/alerts'
  if (method === 'GET' && rest === base) return a.alerts
  if (method === 'GET' && rest === base + '/events') {
    const limit = Math.min(+(url.searchParams.get('limit') ?? 50) || 50, 200)
    return a.events.slice(0, limit)
  }
  if (method === 'POST' && rest === base) {
    need('manage')
    const r = checkRule(json(), { kind: 'metric', metric: '', agg: 'avg', op: '>', threshold: 0, for_secs: 300, channels: [], enabled: true }) as Rule
    if (!r.name) throw fail(400, 'name must be 1-100 characters')
    Object.assign(r, { id: ++nextRule, state: 'ok', state_since: isoNow(), last_value: null, last_eval: '', created_by: USER(), created_at: isoNow() })
    a.alerts.push(r)
    evaluate(a, r)
    emit({ type: 'alerts', app: a.app.slug, data: r })
    return r
  }
  const m = rest.match(/^\/alerts\/(\d+)$/)
  const r = m && a.alerts.find((x) => x.id === +m[1])
  if (m && !r) throw fail(404, 'not found')
  if (r && method === 'PATCH') {
    need('manage')
    Object.assign(r, checkRule(json(), r), { state: 'ok', state_since: isoNow() })
    evaluate(a, r)
    emit({ type: 'alerts', app: a.app.slug, data: r })
    return r
  }
  if (r && method === 'DELETE') {
    need('manage')
    a.alerts.splice(a.alerts.indexOf(r), 1)
    emit({ type: 'alerts', app: a.app.slug })
    return { ok: true }
  }
  return undefined
}

function scopesRoute(a: App, method: string, rest: string, json: () => Json, need: (l: Level) => void): Json {
  if (method === 'GET' && rest === '/scopes') return scopeIds(a).map((id) => scopeView(a, id))
  if (method === 'POST' && rest === '/scopes') {
    need('edit')
    const { id, name } = json()
    if (!scopeIdRe.test(String(id ?? ''))) throw fail(400, 'id must be 1-128 letters, digits or _ . : @ -')
    if (String(name ?? '').length > 200) throw fail(400, 'name is longer than 200 characters')
    upsertScope(a, id, String(name ?? '').trim(), USER())
    emit({ type: 'scopes', app: a.app.slug })
    return { id }
  }
  const m = rest.match(/^\/scopes\/([^/]+)$/)
  if (!m) return undefined
  const id = decodeURIComponent(m[1])
  if (method === 'GET') {
    if (!a.scopes.has(id) && !a.overrides[id]) throw fail(404, 'not found')
    return scopeView(a, id)
  }
  if (method === 'PATCH') {
    need('edit')
    if (!a.schema?.scope) throw fail(400, "this app's schema has no scope, so nothing can be set per scope")
    if (!scopeIdRe.test(id)) throw fail(400, 'scope id must be 1-128 letters, digits or _ . : @ -')
    const req = json()
    if (req.name != null) upsertScope(a, id, String(req.name).trim(), USER())
    let rev = 0
    if (req.values && Object.keys(req.values).length) {
      const clean = checkOverrides(a, req.values)
      upsertScope(a, id, '', USER())
      rev = applyScope(a, id, clean, USER())
    } else emit({ type: 'scopes', app: a.app.slug })
    return { rev }
  }
  if (method === 'DELETE') {
    need('edit')
    const vals = a.overrides[id] ?? {}
    applyScope(a, id, Object.fromEntries(Object.keys(vals).map((k) => [k, null])), USER(),
      Object.fromEntries(Object.keys(vals).map((k) => [k, 'scope removed'])))
    a.scopes.delete(id)
    emit({ type: 'scopes', app: a.app.slug })
    return { ok: true }
  }
  return undefined
}

// ---- admin: notification channels and the backup file ----
class RawBody {
  constructor(public body: Uint8Array<ArrayBuffer>, public headers: Record<string, string>) {}
}
const mask = (u: string) => {
  try { const x = new URL(u); return `${x.protocol}//${x.host}/…` } catch { return '…' }
}
const chanView = (c: Chan) => ({ id: c.id, name: c.name, kind: c.kind, target: mask(c.url), created_at: c.created_at })

function adminRoute(method: string, p: string, json: () => Json): Json {
  if (method === 'GET' && p === '/admin/backup') {
    const body = new Uint8Array(48 * 1024)
    ;[...'SQLite format 3\0'].forEach((ch, i) => (body[i] = ch.charCodeAt(0)))
    const t = new Date().toISOString().replace(/[-:]/g, '').replace('T', '-').slice(0, 15)
    return new RawBody(body, { 'Content-Type': 'application/octet-stream', 'Content-Disposition': `attachment; filename="ayar-backup-${t}.db"` })
  }
  if (method === 'GET' && p === '/admin/channels') return channels.map(chanView)
  const checkUrl = (u: Json) => { if (!/^https?:\/\/[^\s/]+/.test(String(u ?? ''))) throw fail(400, 'url must be an http or https URL') }
  const checkName = (n: string, self = 0) => {
    if (!n || n.length > 100) throw fail(400, 'name must be 1-100 characters')
    if (channels.some((c) => c.name === n && c.id !== self)) throw fail(409, 'a channel with this name already exists')
  }
  if (method === 'POST' && p === '/admin/channels') {
    const req = json()
    const name = String(req.name ?? '').trim()
    checkName(name)
    if (!['discord', 'slack', 'webhook'].includes(req.kind)) throw fail(400, 'kind must be discord, slack or webhook')
    checkUrl(req.url)
    const c: Chan = { id: ++nextId, name, kind: req.kind, url: req.url, created_at: isoNow() }
    channels.push(c)
    return chanView(c)
  }
  const m = p.match(/^\/admin\/channels\/(\d+)(\/test)?$/)
  const c = m && channels.find((x) => x.id === +m[1])
  if (!c) throw fail(404, 'not found')
  if (method === 'POST' && m![2]) {
    if (/\.invalid\b/.test(c.url)) throw fail(502, 'the webhook did not answer (could not resolve host)')
    return { ok: true }
  }
  if (method === 'PATCH' && !m![2]) {
    const req = json()
    if (req.name != null) { checkName(String(req.name).trim(), c.id); c.name = String(req.name).trim() }
    if (req.url != null) { checkUrl(req.url); c.url = req.url }
    return chanView(c)
  }
  if (method === 'DELETE' && !m![2]) {
    channels.splice(channels.indexOf(c), 1)
    for (const a of apps.values()) for (const r of a.alerts) r.channels = r.channels.filter((x) => x !== c.id)
    return { ok: true }
  }
  throw fail(404, 'not found')
}

const realFetch = window.fetch.bind(window)
window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
  const path = typeof input === 'string' ? input : input instanceof URL ? input.pathname + input.search : input.url
  if (!path.startsWith('/ui/api')) return realFetch(input, init)
  await new Promise((r) => setTimeout(r, 120))
  try {
    const out = route((init?.method ?? 'GET').toUpperCase(), path, init?.body as string | undefined)
    if (out instanceof RawBody) return new Response(out.body, { status: 200, headers: out.headers })
    return new Response(JSON.stringify(out), { status: 200, headers: { 'Content-Type': 'application/json' } })
  } catch (e) {
    if (e instanceof HttpError) return new Response(JSON.stringify(e.body), { status: e.status, headers: { 'Content-Type': 'application/json' } })
    console.error(e)
    return new Response(JSON.stringify({ error: 'internal error' }), { status: 500 })
  }
}

// ---- the demo bar: login hint and buttons that act like a connected bot ----
function bar() {
  const el = document.createElement('div')
  el.id = 'demo-bar'
  el.innerHTML = `<b>Demo</b> <span>No server: sample data in your browser. Log in as <code>manti</code> (admin), <code>alex</code> or <code>sam</code>, password <code>${PASSWORD}</code>.</span>
    <button data-a="change">Bot changes its prefix</button>
    <button data-a="reconnect">Bot reconnects</button>
    <button data-x="min" title="Hide or show the demo bar">–</button>`
  const css = document.createElement('style')
  css.textContent = `#demo-bar{position:fixed;inset:auto 12px 12px auto;z-index:99;max-width:min(560px,calc(100vw - 24px));display:flex;flex-wrap:wrap;gap:6px 8px;align-items:center;padding:8px 12px;border:1px solid var(--border-strong);border-left:3px solid var(--warn);border-radius:3px;background:var(--panel);color:var(--text)}
#demo-bar code{font-family:var(--mono);font-size:12px}
#demo-bar.min span,#demo-bar.min button[data-a]{display:none}
.toasts{bottom:96px!important}`
  document.head.append(css)
  document.body.append(el)
  el.addEventListener('click', (ev) => {
    if ((ev.target as HTMLElement).dataset.x === 'min') return void el.classList.toggle('min')
    const a = (ev.target as HTMLElement).dataset.a
    const bot = apps.get('discord-bot')
    if (!bot) return
    if (a === 'change') {
      const next = bot.values.prefix === '?' ? '!' : '?'
      apply(bot, { prefix: next }, 'app:shard-0', { prefix: 'set from Discord with ?prefix' })
    }
    if (a === 'reconnect') {
      bot.instances = []
      bot.offlineSince = Date.now()
      emit({ type: 'presence', app: 'discord-bot', data: { instances: 0 } })
      setTimeout(() => {
        bot.instances = ['shard-0', 'shard-1'].map((instance) => ({
          instance, sdk: 'go/0.1.0', connected_at: new Date().toISOString(), acked_rev: bot.app.rev,
        }))
        emit({ type: 'presence', app: 'discord-bot', data: { instances: 2 } })
      }, 1500)
    }
  })
}
if (document.body) bar()
else addEventListener('DOMContentLoaded', bar)
