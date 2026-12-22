import { createContext, useContext, useEffect, useRef } from "react"

export type Draft = { setDirty: (dirty: boolean) => void; ask: () => void }

export const DraftContext = createContext<Draft | null>(null)

/**
 * Reports a form's draft to its GuardedSheet and returns the Cancel handler. `draft` is
 * everything the person can change, as a value that serialises; the sheet counts as changed
 * once it differs from what it was on first render. A form that also shows outside a sheet
 * passes `outside`, which Cancel calls there.
 */
export function useDraft(draft: unknown, outside: () => void = () => {}): () => void {
  const sheet = useContext(DraftContext)
  const text = JSON.stringify(draft)
  const first = useRef(text)
  const setDirty = sheet?.setDirty
  useEffect(() => {
    setDirty?.(text !== first.current)
  }, [setDirty, text])
  return sheet?.ask ?? outside
}
