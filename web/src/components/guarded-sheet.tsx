import { useCallback, useMemo, useRef, type ReactNode } from "react"

import { Sheet } from "@/components/ui/sheet"
import { useConfirm } from "@/hooks/use-confirm"
import { DraftContext } from "@/hooks/use-draft"

/**
 * A Sheet that asks "Discard this Channel?" before it closes with unsaved changes, on Escape,
 * a click outside or Cancel. The form inside tells it with `useDraft`. Close it without asking
 * (after a save) by calling `onClose` directly.
 */
export function GuardedSheet({
  thing,
  open = true,
  onClose,
  children,
}: {
  /** What the sheet edits, as the title asks about it: "Channel", "Rule". */
  thing: string
  open?: boolean
  onClose: () => void
  children: ReactNode
}) {
  const confirm = useConfirm()
  const dirty = useRef(false)
  const ask = useCallback(async () => {
    const ok =
      !dirty.current ||
      (await confirm({
        title: `Discard this ${thing}?`,
        body: <p>What you changed here isn't saved.</p>,
        confirmLabel: "Discard",
        cancelLabel: "Keep editing",
        destructive: true,
      }))
    if (ok) {
      dirty.current = false
      onClose()
    }
  }, [confirm, onClose, thing])
  const value = useMemo(
    () => ({ setDirty: (d: boolean) => void (dirty.current = d), ask: () => void ask() }),
    [ask],
  )
  return (
    <Sheet open={open} onOpenChange={(o) => !o && value.ask()}>
      <DraftContext value={value}>{children}</DraftContext>
    </Sheet>
  )
}
