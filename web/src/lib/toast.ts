import { useSyncExternalStore } from "react"

export type ToastKind = "success" | "error"

export type Toast = {
  id: number
  kind: ToastKind
  message: string
  /** Puts back what the save changed. Shows an Undo button. */
  undo?: () => Promise<unknown>
  /** The id of the element the message is about. Shows a Show button that scrolls to it and focuses it. */
  show?: string
}

let toasts: Toast[] = []
let nextId = 1
const listeners = new Set<() => void>()

function emit() {
  for (const l of listeners) l()
}

function add(t: Omit<Toast, "id">) {
  toasts = [...toasts, { ...t, id: nextId++ }]
  emit()
}

function dismiss(id: number) {
  toasts = toasts.filter((t) => t.id !== id)
  emit()
}

/** The one place a save or a failure is told. Mounted once, as the Toaster beside the ConfirmProvider. */
export const toast = {
  success: (message: string, options: { undo?: () => Promise<unknown> } = {}) =>
    add({ kind: "success", message, undo: options.undo }),
  error: (message: string, options: { show?: string } = {}) => add({ kind: "error", message, show: options.show }),
  dismiss,
  /** Takes Undo: puts it back, then says so, or says why not. */
  async undo(t: Toast) {
    dismiss(t.id)
    try {
      await t.undo?.()
      add({ kind: "success", message: "Undone." })
    } catch (e) {
      add({ kind: "error", message: `Couldn't undo: ${e instanceof Error ? e.message : String(e)}` })
    }
  },
  clear() {
    toasts = []
    emit()
  },
}

export function useToasts(): Toast[] {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l)
      return () => listeners.delete(l)
    },
    () => toasts,
  )
}

/** Scrolls to the element and focuses it, so the control that failed is in view. */
export function showElement(id: string) {
  const el = document.getElementById(id)
  if (!el) return
  el.scrollIntoView?.({ block: "center", behavior: "smooth" })
  if (!el.matches("a[href], button, input, select, textarea, [tabindex]")) el.tabIndex = -1
  el.focus({ preventScroll: true })
}
