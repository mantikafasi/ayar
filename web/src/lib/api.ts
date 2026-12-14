// Small fetch wrapper for the dashboard API. Writes carry the CSRF token.

let csrf = ''
const apiBase = '/ui/api'

export class ApiError extends Error {
  status: number
  errors: Record<string, string>
  constructor(status: number, message: string, errors: Record<string, string> = {}) {
    super(message)
    this.status = status
    this.errors = errors
  }
}

let onUnauthorized: () => void = () => {}
export function setUnauthorizedHandler(f: () => void) {
  onUnauthorized = f
}

export async function api<T = any>(method: string, path: string, body?: unknown, raw = false): Promise<T> {
  const headers: Record<string, string> = {}
  if (method !== 'GET') headers['X-CSRF-Token'] = csrf
  let payload: BodyInit | undefined
  if (body !== undefined) {
    if (raw) {
      payload = body as string
    } else {
      headers['Content-Type'] = 'application/json'
      payload = JSON.stringify(body)
    }
  }
  const res = await fetch(apiBase + path, { method, headers, body: payload, credentials: 'same-origin' })
  const data = await res.json().catch(() => ({}))
  if (res.status === 401 && path !== '/login' && !path.startsWith('/passkey/')) onUnauthorized()
  if (!res.ok) throw new ApiError(res.status, data.error ?? res.statusText, data.errors ?? {})
  return data as T
}

export interface Me {
  user: string
  id: number
  role: 'admin' | 'user'
  csrf: string
  public_url?: string
}

// setSession stores the CSRF token from a sign-in response.
export function setSession(m: Me) {
  csrf = m.csrf
}

export async function me(): Promise<Me | null> {
  try {
    const m = await api<Me>('GET', '/me')
    csrf = m.csrf
    return m
  } catch {
    return null
  }
}

export async function login(username: string, password: string): Promise<Me> {
  const m = await api<Me>('POST', '/login', { username, password })
  csrf = m.csrf
  return m
}

export async function logout() {
  await api('POST', '/logout').catch(() => {})
  csrf = ''
}

// download fetches a file from the API and saves it with the name the server gives.
export async function download(path: string, fallbackName: string): Promise<number> {
  const res = await fetch(apiBase + path, { credentials: 'same-origin' })
  if (res.status === 401) onUnauthorized()
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    throw new ApiError(res.status, data.error ?? res.statusText)
  }
  const blob = await res.blob()
  const name = /filename="?([^";]+)"?/.exec(res.headers.get('Content-Disposition') ?? '')?.[1] ?? fallbackName
  if (typeof URL.createObjectURL === 'function') {
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = name
    document.body.append(a)
    a.click()
    a.remove()
    setTimeout(() => URL.revokeObjectURL(url), 10000)
  }
  return blob.size
}
