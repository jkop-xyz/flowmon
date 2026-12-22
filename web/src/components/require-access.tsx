import { Outlet, useLocation } from "react-router"

import { useSession } from "@/hooks/use-can"
import { pageAccess } from "@/lib/navigation"
import { NoAccessPage } from "@/pages/placeholder-page"

/** Opens the routes below only where the user holds the permission of the page, or of the sidebar item it belongs to. */
export function RequireAccess() {
  const { pathname } = useLocation()
  const permissions = useSession()?.permissions ?? []
  const access = pageAccess(pathname)
  return !access || permissions.includes(access.permission) ? <Outlet /> : <NoAccessPage title={access.title} />
}
