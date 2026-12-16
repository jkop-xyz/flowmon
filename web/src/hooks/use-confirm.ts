import { createContext, useContext, type ReactNode } from "react"

export type ConfirmOptions = {
  /** Names the thing: "Ignore edge-router?" */
  title: string
  /** What stops, and how to undo it. */
  body: ReactNode
  /** The verb on the button: "Ignore edge-router", never "OK". */
  confirmLabel: string
  /** The button that backs out; "Cancel" unless the question has a better word, such as "Keep editing". */
  cancelLabel?: string
  /** Draws the button in the destructive colour. */
  destructive?: boolean
}

export type Confirm = (options: ConfirmOptions) => Promise<boolean>

export const ConfirmContext = createContext<Confirm | null>(null)

/** Asks in the app instead of the browser. Resolves true on the button, false on Cancel, Escape or a click outside. */
export function useConfirm(): Confirm {
  const confirm = useContext(ConfirmContext)
  if (!confirm) throw new Error("useConfirm needs a ConfirmProvider above it")
  return confirm
}
