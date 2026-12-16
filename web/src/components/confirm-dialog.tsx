import { useCallback, useRef, useState, type ReactNode } from "react"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { ConfirmContext, type Confirm, type ConfirmOptions } from "@/hooks/use-confirm"

type Asking = { options: ConfirmOptions; open: boolean; answer: (ok: boolean) => void }

export function ConfirmProvider({ children }: { children: ReactNode }) {
  // The question stays after an answer, so the dialog keeps its words while it fades out.
  const [asking, setAsking] = useState<Asking>()
  // Where focus goes when the dialog closes, and the question still waiting for an answer.
  const back = useRef<HTMLElement | null>(null)
  const pending = useRef<(ok: boolean) => void>(undefined)
  const confirm = useCallback<Confirm>((options) => {
    pending.current?.(false)
    back.current = returnTarget()
    return new Promise<boolean>((resolve) => {
      const answer = (ok: boolean) => {
        if (pending.current === answer) pending.current = undefined
        setAsking((a) => (a?.answer === answer ? { ...a, open: false } : a))
        resolve(ok)
      }
      pending.current = answer
      setAsking({ options, open: true, answer })
    })
  }, [])

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      <Dialog open={asking?.open ?? false} onOpenChange={(open) => !open && asking?.answer(false)}>
        <DialogContent
          role="alertdialog"
          onCloseAutoFocus={(e) => {
            e.preventDefault()
            back.current?.focus()
          }}
          className="top-1/2 left-1/2 w-[28rem] max-w-[calc(100vw-2rem)] -translate-x-1/2 -translate-y-1/2 gap-4 rounded-xl border p-5"
        >
          <DialogTitle>{asking?.options.title}</DialogTitle>
          <DialogDescription asChild>
            <div className="flex flex-col gap-2">{asking?.options.body}</div>
          </DialogDescription>
          <div className="flex flex-wrap justify-end gap-2">
            <Button variant="outline" onClick={() => asking?.answer(false)}>
              {asking?.options.cancelLabel ?? "Cancel"}
            </Button>
            <Button
              variant={asking?.options.destructive ? "destructive" : "default"}
              onClick={() => asking?.answer(true)}
            >
              {asking?.options.confirmLabel}
            </Button>
          </div>
        </DialogContent>
      </Dialog>
    </ConfirmContext.Provider>
  )
}

/**
 * What to focus when the dialog closes. A menu item unmounts with its menu, so from a menu
 * that is the menu's trigger; otherwise it is whatever has focus now.
 */
function returnTarget(): HTMLElement | null {
  const active = document.activeElement
  if (!(active instanceof HTMLElement)) return null
  const menu = active.closest('[role="menu"]')
  if (!menu) return active
  return document.querySelector<HTMLElement>(`[aria-controls="${CSS.escape(menu.id)}"]`) ?? active
}
