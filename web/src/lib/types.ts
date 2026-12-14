export type FieldType =
  | 'string' | 'text' | 'int' | 'float' | 'bool' | 'enum'
  | 'list' | 'duration' | 'secret' | 'json'
  | 'color' | 'url' | 'email' | 'time' | 'date' | 'multiselect' | 'map'

export type Widget = 'slider' | 'segmented' | 'radio' | 'textarea' | 'tags' | 'checkbox' | 'checkboxes'
export type Access = 'view' | 'edit' | 'manage'

export interface Field {
  key: string
  type: FieldType
  label?: string
  help?: string
  default?: unknown
  required?: boolean
  restart?: boolean
  min_len?: number
  max_len?: number
  pattern?: string
  min?: number | string
  max?: number | string
  step?: number
  options?: string[]
  item?: 'string' | 'int' | 'float' | 'bool'
  max_items?: number
  widget?: Widget
  placeholder?: string
  unit?: string
  readonly?: boolean
  show_if?: { key: string; equals: unknown }
  scoped?: boolean
}

export interface Section {
  id: string
  label?: string
  description?: string
  collapsed?: boolean
  scoped?: boolean
  fields: Field[]
}

export interface Schema {
  app?: string
  name?: string
  sections: Section[]
  dashboard?: { panels: Panel[] }
  scope?: ScopeDef
  actions?: Action[]
}

// What an app's settings can be overridden per: servers, hosts, tenants...
export interface ScopeDef {
  label: string
  plural?: string
  help?: string
}

export interface Action {
  id: string
  label?: string
  help?: string
  confirm?: string
  danger?: boolean
  scoped?: boolean
  target?: 'one' | 'all'
  access?: 'edit' | 'manage'
  timeout?: string
  fields?: Field[]
}

export interface ScopeView {
  id: string
  name: string
  added_by: string
  created_at: number
  seen_at: number
  overrides: number
  values: Record<string, unknown>
  secrets_set: string[]
}

export interface RunResult {
  instance: string
  ok: boolean
  message?: string
  output?: string
  at: number
}

export interface Run {
  id: number
  action: string
  label: string
  scope?: string
  params: Record<string, unknown> | null
  actor: string
  status: 'running' | 'ok' | 'error' | 'timeout' | 'offline'
  message?: string
  results: RunResult[] | null
  started_at: number
  finished_at?: number
}

export type AlertOp = '>' | '>=' | '<' | '<=' | '=='
export type AlertAgg = 'avg' | 'max' | 'min' | 'sum' | 'last'

export interface AlertRule {
  id: number
  name: string
  kind: 'metric' | 'offline'
  metric: string
  agg: AlertAgg
  op: AlertOp
  threshold: number
  for_secs: number
  channels: number[]
  enabled: boolean
  state: 'ok' | 'firing'
  state_since: string
  last_value: number | null
  last_eval: string
  created_by: string
  created_at: string
}

export interface AlertEvent {
  id: number
  rule_id: number
  rule_name: string
  state: 'ok' | 'firing'
  value: number | null
  message: string
  sent: boolean
  at: string
}

export type ChannelKind = 'discord' | 'slack' | 'webhook'

export interface Channel {
  id: number
  name: string
  kind: ChannelKind
  target: string
  created_at: string
}

export interface Panel {
  title?: string
  metrics: string[]
  type?: 'line' | 'area' | 'bar' | 'stat' | 'gauge'
  agg?: 'avg' | 'min' | 'max' | 'sum' | 'count' | 'last' | 'rate'
  unit?: string
  min?: number
  max?: number
  width?: number
}

export interface Series {
  name: string
  last: number
  last_ts: number
  count: number
}

export interface MetricsInfo {
  series: Series[]
  panels: Panel[] | null
  retention_days: number
}

export interface Bucket {
  ts: number
  v: number
}

export interface User {
  id: number
  username: string
  role: 'admin' | 'user'
  created_at: number
  access: Record<string, Access>
  passkeys: number
}

export interface Passkey {
  id: string
  name: string
  created_at: number
  last_used_at: number
}

export interface Token {
  id: number
  name: string
  created_at: number
  last_used_at: number
}

export interface AppSummary {
  slug: string
  name: string
  schema_hash: string
  rev: number
  created_at: number
  online: number
  has_schema: boolean
  access?: Access
}

export interface Instance {
  instance: string
  sdk: string
  connected_at: string
  acked_rev: number
}

export interface AppDetail {
  app: AppSummary
  schema: Schema | null
  values: Record<string, unknown>
  secrets_set: string[]
  rev: number
  instances: Instance[]
  access: Access
}

export interface Change {
  id: number
  rev: number
  scope?: string
  key: string
  old: unknown
  new: unknown
  actor: string
  note?: string
  at: number
}

export interface UIEvent {
  type: 'change' | 'presence' | 'schema' | 'apps' | 'rejected' | 'metrics' | 'users' | 'scopes' | 'action' | 'alerts'
  app?: string
  data?: any
}
