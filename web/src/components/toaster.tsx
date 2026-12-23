import { Check, X } from "lucide-react"
import { useEffect, useState } from "react"

import { Button } from "@/components/ui/button"
import { useNavigate } from "@/hooks/use-navigate"
import { showElement, toast, toasterAttribute, useToasts, type Toast } from "@/lib/toast"
import { cn } from "@/lib/utils"

/** A saved toast fades after this long; one with Undo waits longer. An error stays until dismissed. */
const savedMs = 5000
const undoMs = 9000

const modalOpen = () => !!document.querySelector('[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]')

/** Whether a sheet or dialog is open: it holds focus, so nothing behind it, a toast included, can be reached. */
function useModalOpen() {
  const [open, setOpen] = useState(modalOpen)
  useEffect(() => {
    const observer = new MutationObserver(() => setOpen(modalOpen()))
    observer.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ["data-state"] })
    return () => observer.disconnect()
  }, [])
  return open
}

/**
 * The messages a save, an Undo or a failure leaves. Success is announced politely and an error
 * at once. Nothing here takes focus: Undo and Show are buttons you tab to. A toast waits while
 * the pointer or focus is on it, and one with Undo also while a sheet or dialog is open, because
 * the keyboard can't reach it there. On a phone toasts sit at the top, clear of a sheet's buttons.
 */
export function Toaster() {
  const toasts = useToasts()
  const modal = useModalOpen()
  return (
    <div
      {...{ [toasterAttribute]: "" }}
      className="pointer-events-none fixed inset-x-4 top-4 z-[60] flex flex-col gap-2 sm:inset-x-auto sm:top-auto sm:right-4 sm:bottom-4 sm:w-full sm:max-w-sm"
    >
      <div role="status" aria-live="polite" className="flex flex-col gap-2">
        {toasts.filter((t) => t.kind === "success").map((t) => <ToastItem key={t.id} toast={t} modal={modal} />)}
      </div>
      <div role="alert" className="flex flex-col gap-2">
        {toasts.filter((t) => t.kind === "error").map((t) => <ToastItem key={t.id} toast={t} modal={modal} />)}
      </div>
    </div>
  )
}

function ToastItem({ toast: t, modal }: { toast: Toast; modal: boolean }) {
  const navigate = useNavigate()
  // The pointer or focus is on the toast: it stays until they leave (WCAG 2.2.1).
  const [held, setHeld] = useState(false)
  const paused = held || (modal && !!t.undo)
  useEffect(() => {
    if (t.kind === "error" || paused) return
    const timer = setTimeout(() => toast.dismiss(t.id), t.undo ? undoMs : savedMs)
    return () => clearTimeout(timer)
  }, [t, paused])
  const failed = t.kind === "error"
  return (
    <div
      onPointerEnter={() => setHeld(true)}
      onPointerLeave={() => setHeld(false)}
      onFocus={() => setHeld(true)}
      onBlur={() => setHeld(false)}
      className={cn(
        "pointer-events-auto flex items-start gap-2 rounded-lg border bg-popover p-3 text-sm text-popover-foreground shadow-lg",
        failed && "border-destructive/50",
      )}
    >
      {failed ? (
        <X aria-hidden className="mt-0.5 size-4 shrink-0 text-destructive" />
      ) : (
        <Check aria-hidden className="mt-0.5 size-4 shrink-0 text-success" />
      )}
      <span className="min-w-0 flex-1 break-words">{t.message}</span>
      {t.undo && (
        <Button size="sm" variant="outline" onClick={() => void toast.undo(t)}>
          Undo
        </Button>
      )}
      {t.show && (
        <Button
          size="sm"
          variant="outline"
          onClick={() => {
            void showElement(t.show!, (hash) => void navigate({ hash }, { replace: true }))
            toast.dismiss(t.id)
          }}
        >
          Show
        </Button>
      )}
      <Button size="icon-xs" variant="ghost" aria-label="Dismiss" onClick={() => toast.dismiss(t.id)}>
        <X />
      </Button>
    </div>
  )
}
