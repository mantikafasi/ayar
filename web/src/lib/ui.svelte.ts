// Toasts and dialogs that replace alert/confirm/prompt.

export interface Toast {
  id: number
  text: string
  kind: 'ok' | 'error' | 'info'
}

export const toasts = $state<Toast[]>([])
let nextId = 1

export function toast(text: string, kind: Toast['kind'] = 'ok', ms = 3500) {
  const t = { id: nextId++, text, kind }
  toasts.push(t)
  setTimeout(() => {
    const i = toasts.findIndex((x) => x.id === t.id)
    if (i >= 0) toasts.splice(i, 1)
  }, ms)
}

export interface Ask {
  title: string
  body?: string
  confirm?: string
  danger?: boolean
  // When set, the dialog has a text box; the promise gets its value.
  input?: { label: string; placeholder?: string; mustEqual?: string; type?: string; value?: string }
}

interface Open extends Ask {
  resolve: (v: string | boolean | null) => void
}

export const dialog = $state<{ open: Open | null }>({ open: null })

// ask shows a dialog. It resolves true (or the typed text) on confirm, and
// false (or null) on cancel.
export function ask(a: Ask & { input: NonNullable<Ask['input']> }): Promise<string | null>
export function ask(a: Ask): Promise<boolean>
export function ask(a: Ask): Promise<any> {
  return new Promise((resolve) => {
    dialog.open?.resolve(a.input ? null : false)
    dialog.open = { ...a, resolve }
  })
}

export function closeDialog(v: string | boolean | null) {
  const o = dialog.open
  dialog.open = null
  o?.resolve(v)
}
