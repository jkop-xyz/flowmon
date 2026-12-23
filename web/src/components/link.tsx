import type { ComponentProps } from "react"
import { Link as RouterLink, Navigate as RouterNavigate, NavLink as RouterNavLink, useLocation } from "react-router"

import { carryShared } from "@/lib/shared-search"

/*
 * Every link inside Flowmon: react-router's own, carrying the page's time range and Exporter and
 * nothing else of its query (lib/shared-search.ts).
 */

export function Link({ to, ...props }: ComponentProps<typeof RouterLink>) {
  return <RouterLink to={carryShared(to, useLocation().search)} {...props} />
}

/** `reset` drops the time range and Exporter too, for the one link that starts over. */
export function NavLink({ to, reset, ...props }: ComponentProps<typeof RouterNavLink> & { reset?: boolean }) {
  const { search } = useLocation()
  return <RouterNavLink to={reset ? to : carryShared(to, search)} {...props} />
}

export function Navigate({ to, ...props }: ComponentProps<typeof RouterNavigate>) {
  return <RouterNavigate to={carryShared(to, useLocation().search)} {...props} />
}
