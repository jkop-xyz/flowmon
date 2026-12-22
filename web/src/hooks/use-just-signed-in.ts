import { createContext, useContext } from "react"

/**
 * True when the app was mounted right after a sign-in, from the sign-in or setup screen, and
 * false on a plain first load or a reload. A sign-in is the one time focus has to be put on the
 * page, because the form it was on is gone.
 */
export const JustSignedInContext = createContext(false)

export const useJustSignedIn = () => useContext(JustSignedInContext)
