import { useLocation } from "react-router"

import { Navigate } from "@/components/link"
import { redirectTarget } from "@/lib/redirects"

/** An old address: sends the visitor to where the page lives now (see lib/redirects.ts). */
export function RedirectTo() {
  const { pathname, search, hash } = useLocation()
  const to = redirectTarget(pathname, search, hash)
  return to ? <Navigate to={to} replace /> : null
}
