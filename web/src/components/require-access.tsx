import { Outlet, useLocation } from "react-router"

import { useSession } from "@/hooks/use-can"
import { canOpenPath } from "@/lib/navigation"
import { NotFoundPage } from "@/pages/placeholder-page"

/** Opens the routes below only where the user holds the permission of the sidebar item they belong to. */
export function RequireAccess() {
  const { pathname } = useLocation()
  const permissions = useSession()?.permissions ?? []
  return canOpenPath(pathname, permissions) ? <Outlet /> : <NotFoundPage />
}
