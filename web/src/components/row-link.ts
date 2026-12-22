import { createContext, useContext } from "react"

/**
 * What a ResponsiveTable row's link means for the names in its cells. `{ to }`: the desktop
 * title cell of a row that links, so its name links to the row's own place. "plain": a phone
 * row that opens something, whose stretched link or button covers its text, so a name in it
 * is text. Undefined everywhere else: a name links to its own page.
 */
export type RowLink = { to: string } | "plain" | undefined

export const RowLinkContext = createContext<RowLink>(undefined)

export const useRowLink = () => useContext(RowLinkContext)
