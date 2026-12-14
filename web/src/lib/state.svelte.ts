// Shared state: who is signed in and the list of apps they can see.
import { api, type Me } from './api'
import { onEvent, onReconnect } from './events'
import type { AppSummary } from './types'

export const session = $state<{ me: Me | null }>({ me: null })
export const apps = $state<{ list: AppSummary[] | null; error: string }>({ list: null, error: '' })

export const isAdmin = () => session.me?.role === 'admin'

export async function loadApps() {
  try {
    apps.list = await api<AppSummary[]>('GET', '/apps')
    apps.error = ''
  } catch (e: any) {
    apps.error = e.message
  }
}

let wired = false
export function wireApps() {
  if (wired) return
  wired = true
  onEvent((e) => {
    if (!apps.list) return
    if (e.type === 'apps' || e.type === 'schema') return void loadApps()
    const a = apps.list.find((x) => x.slug === e.app)
    if (!a) return
    if (e.type === 'presence') a.online = e.data.instances
    if (e.type === 'change') a.rev = e.data.rev
  })
  onReconnect(loadApps)
}

const ranks: Record<string, number> = { view: 1, edit: 2, manage: 3 }
// atLeast reports whether an access level is at least another one.
export const atLeast = (have: string | undefined, need: string) => (ranks[have ?? ''] ?? 0) >= ranks[need]
