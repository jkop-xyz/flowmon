import { createContext, useContext } from "react"

/**
 * The id of the title of the CollapsibleRow a control sits in. A switch or radio that says only
 * "Observes multiple points" or "By interface" is the same in every open row; naming it by the
 * row's title first ("edge-router, By interface") tells them apart (`choiceNaming`).
 */
export const RowTitleContext = createContext<string | undefined>(undefined)

export const useRowTitle = () => useContext(RowTitleContext)
