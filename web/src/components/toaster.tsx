import { Check, X } from "lucide-react"
import { useEffect } from "react"

import { Button } from "@/components/ui/button"
import { showElement, toast, useToasts, type Toast } from "@/lib/toast"
import { cn } from "@/lib/utils"

/** A saved toast fades after this long; one with Undo waits longer. An error stays until dismissed. */
const savedMs = 5000
const undoMs = 9000

/**
 * The messages a save, an Undo or a failure leaves. Success is announced politely and an error
 * at once. Nothing here takes focus: Undo and Show are buttons you tab to.
 */
export function Toaster() {
  const toasts = useToasts()
  return (
    <div className="pointer-events-none fixed right-4 bottom-4 z-[60] flex w-[calc(100vw-2rem)] max-w-sm flex-col gap-2">
      <ol role="status" aria-live="polite" className="flex flex-col gap-2">
        {toasts.filter((t) => t.kind === "success").map((t) => <ToastItem key={t.id} toast={t} />)}
      </ol>
      <ol role="alert" className="flex flex-col gap-2">
        {toasts.filter((t) => t.kind === "error").map((t) => <ToastItem key={t.id} toast={t} />)}
      </ol>
    </div>
  )
}

function ToastItem({ toast: t }: { toast: Toast }) {
  useEffect(() => {
    if (t.kind === "error") return
    const timer = setTimeout(() => toast.dismiss(t.id), t.undo ? undoMs : savedMs)
    return () => clearTimeout(timer)
  }, [t])
  const failed = t.kind === "error"
  return (
    <li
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
            showElement(t.show!)
            toast.dismiss(t.id)
          }}
        >
          Show
        </Button>
      )}
      <Button size="icon-xs" variant="ghost" aria-label="Dismiss" onClick={() => toast.dismiss(t.id)}>
        <X />
      </Button>
    </li>
  )
}
