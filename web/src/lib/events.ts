// One EventSource for the whole dashboard; pages subscribe to it.
import type { UIEvent } from './types'

type Listener = (e: UIEvent) => void
const listeners = new Set<Listener>()
let source: EventSource | null = null
const reconnectListeners = new Set<() => void>()

export function startEvents() {
  if (source) return
  source = new EventSource('/ui/events')
  let wasDown = false
  source.onmessage = (m) => {
    try {
      const e = JSON.parse(m.data) as UIEvent
      listeners.forEach((l) => l(e))
    } catch {}
  }
  source.onerror = () => {
    wasDown = true
  }
  source.onopen = () => {
    // After a gap, pages refetch so nothing is missed.
    if (wasDown) reconnectListeners.forEach((l) => l())
    wasDown = false
  }
}

export function stopEvents() {
  source?.close()
  source = null
}

export function onEvent(l: Listener): () => void {
  listeners.add(l)
  return () => listeners.delete(l)
}

export function onReconnect(l: () => void): () => void {
  reconnectListeners.add(l)
  return () => reconnectListeners.delete(l)
}
