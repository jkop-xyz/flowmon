import { createContext, useContext, useEffect } from "react"

/** Where a detail page tells the app shell what it is about, for the browser tab's title. */
export const PageSubjectContext = createContext<(subject: string | undefined) => void>(() => {})

/** A detail page names what it shows ("printer-1") once it knows, so the tab says so. */
export function usePageSubject(subject: string | undefined) {
  const set = useContext(PageSubjectContext)
  useEffect(() => {
    set(subject)
    return () => set(undefined)
  }, [set, subject])
}
