import { useCallback } from "react"
import { useLocation, useNavigate as useRouterNavigate, type NavigateOptions, type To } from "react-router"

import { carryShared } from "@/lib/shared-search"

/** react-router's navigate, where an address carries the page's time range and Exporter as a link does (lib/shared-search.ts). */
export function useNavigate() {
  const navigate = useRouterNavigate()
  const { search } = useLocation()
  return useCallback(
    (to: To | number, options?: NavigateOptions) =>
      typeof to === "number" ? navigate(to) : navigate(carryShared(to, search), options),
    [navigate, search],
  )
}
