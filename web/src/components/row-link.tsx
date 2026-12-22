import { createContext, useContext, type ReactNode } from "react"
import { Link } from "react-router"

/**
 * What a ResponsiveTable row's link means for the names in its cells. `{ to }`: the desktop
 * title cell of a row that links, so its name links to the row's own place. "plain": a phone
 * row that opens something, whose stretched link or button covers its text, so a name in it
 * is text. Undefined everywhere else: a name links to its own page.
 */
export type RowLink = { to: string } | "plain" | undefined

export const RowLinkContext = createContext<RowLink>(undefined)

export const useRowLink = () => useContext(RowLinkContext)

/** A title cell's text that links to its row's `to` on a desktop, and is text in a phone's row. */
export function RowTitleLink({ className, title, children }: { className?: string; title?: string; children: ReactNode }) {
  const link = useRowLink()
  if (typeof link !== "object") {
    return (
      <span className={className} title={title}>
        {children}
      </span>
    )
  }
  return (
    <Link to={link.to} className={`underline-offset-4 hover:underline ${className ?? ""}`} title={title}>
      {children}
    </Link>
  )
}
