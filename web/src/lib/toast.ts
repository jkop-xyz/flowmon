import { useSyncExternalStore } from "react"

import { UserGone } from "@/lib/api"

/** Marks the Toaster, so a click on a toast isn't a click outside the sheet or dialog that is open. */
export const toasterAttribute = "data-toaster"

const withinToaster = (target: EventTarget | null) => target instanceof Element && !!target.closest(`[${toasterAttribute}]`)

// A touch tap is "outside" only at its click, after the toast's own handler removed the button
// from the page, so where the press began is noted while the button is still there.
let pressInToaster = false
if (typeof document !== "undefined") {
  document.addEventListener("pointerdown", (e) => void (pressInToaster = withinToaster(e.target)), true)
}

/** Whether an event from a modal's "interact outside" came from the Toaster. */
export function inToaster(target: EventTarget | null) {
  return target instanceof Element && !target.isConnected ? pressInToaster : withinToaster(target)
}

export type ToastKind = "success" | "error"

export type Toast = {
  id: number
  kind: ToastKind
  message: string
  /** Puts back what the save changed. Shows an Undo button. */
  undo?: () => Promise<unknown>
  /** What Undo says when it worked; "Undone." without it. */
  undone?: string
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
  // The same words twice (a quick second click) are one toast, shown again from the start.
  toasts = [...toasts.filter((o) => !(o.kind === t.kind && o.message === t.message)), { ...t, id: nextId++ }]
  emit()
}

function dismiss(id: number) {
  toasts = toasts.filter((t) => t.id !== id)
  emit()
}

/** The one place a save or a failure is told. Mounted once, as the Toaster beside the ConfirmProvider. */
export const toast = {
  success: (message: string, options: { undo?: () => Promise<unknown>; undone?: string } = {}) =>
    add({ kind: "success", message, undo: options.undo, undone: options.undone }),
  error: (message: string, options: { show?: string } = {}) => add({ kind: "error", message, show: options.show }),
  dismiss,
  /** Takes Undo: puts it back, then says so, or says why not. */
  async undo(t: Toast) {
    dismiss(t.id)
    try {
      await t.undo?.()
      add({ kind: "success", message: t.undone ?? "Undone." })
    } catch (e) {
      if (e instanceof UserGone) return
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

const nextFrame = () => new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))

/**
 * Scrolls to the element and focuses it, so the control that failed is in view. A control in a
 * closed row is shown by opening each closed row around it, outermost first, the way a link
 * to the row's `#id` does (`goTo` navigates there), and focusing once it is on screen.
 */
export async function showElement(id: string, goTo: (hash: string) => void) {
  const el = document.getElementById(id)
  if (!el) return
  const closed = () => [...document.querySelectorAll<HTMLElement>('[data-slot="collapsible-content"][data-state="closed"]')].filter((c) => c.contains(el))
  for (const content of closed()) {
    const row = content.closest<HTMLElement>('[data-slot="collapsible"]')
    if (!row?.id) continue
    goTo(`#${row.id}`)
    // The row opens on the next render; give it a few frames.
    for (let i = 0; i < 30 && content.dataset.state === "closed"; i++) await nextFrame()
  }
  el.scrollIntoView?.({ block: "center", behavior: "smooth" })
  if (!el.matches("a[href], button, input, select, textarea, [tabindex]")) el.tabIndex = -1
  el.focus({ preventScroll: true })
}
