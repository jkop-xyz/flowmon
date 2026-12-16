import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Fragment, useEffect, useRef } from "react"
import { Link, Outlet, useLocation } from "react-router"

import { AppSidebar } from "@/components/app-sidebar"
import { ConnectionPill } from "@/components/connection-pill"
import { ExporterPicker } from "@/components/exporter-picker"
import { ModeToggle } from "@/components/mode-toggle"
import { TimeRangePicker } from "@/components/time-range-picker"
import { UserMenu } from "@/components/user-menu"
import { Badge } from "@/components/ui/badge"
import { SidebarInset, SidebarProvider, SidebarTrigger } from "@/components/ui/sidebar"
import { SearchBox } from "@/components/search-box"
import { StatusBanners } from "@/components/status-banners"
import { useConnection } from "@/hooks/use-connection"
import { healthKey } from "@/lib/connection"
import { useSidebarOpen } from "@/hooks/use-sidebar-open"
import { appStoreNames, fetchHealth, fetchStatus } from "@/lib/api"
import { engineStores } from "@/lib/stores"
import { routeMeta } from "@/lib/navigation"
import { cn } from "@/lib/utils"

/**
 * The version, and the one place that watches Flowmon come back. While it can't be reached the
 * health check asks every few seconds, so recovery shows within seconds rather than at the next
 * poll; once an answer arrives, the queries that failed are asked for again.
 */
function ServerStatus() {
  const client = useQueryClient()
  const { unreachable } = useConnection()
  const health = useQuery({
    queryKey: healthKey,
    queryFn: ({ signal }) => fetchHealth(signal),
    refetchInterval: unreachable ? 3_000 : 30_000,
  })
  const was = useRef(unreachable)
  useEffect(() => {
    if (was.current && !unreachable) void client.refetchQueries({ predicate: (q) => q.state.status === "error" })
    was.current = unreachable
  }, [client, unreachable])

  if (!health.data) return null
  const { version } = health.data
  return (
    <Badge variant="secondary" className="hidden sm:inline-flex">
      {/^\d/.test(version) ? `v${version}` : version}
    </Badge>
  )
}

/** The version and which databases are in use, on every page. */
function AppFooter() {
  const health = useQuery({ queryKey: healthKey, queryFn: ({ signal }) => fetchHealth(signal), refetchInterval: 30_000 })
  const status = useQuery({ queryKey: ["status"], queryFn: ({ signal }) => fetchStatus(signal), refetchInterval: 15_000 })
  const version = health.data?.version
  const driver = status.data?.appStore?.driver
  return (
    <footer className="flex flex-wrap items-center justify-center gap-x-3 gap-y-1 border-t px-4 py-3 text-xs text-muted-foreground">
      <a
        href="https://github.com/jkop-xyz/flowmon"
        target="_blank"
        rel="noreferrer"
        className="underline-offset-4 hover:underline"
      >
        Flowmon {version ? (/^\d/.test(version) ? `v${version}` : version) : ""}
      </a>
      {driver && (
        <>
          <span aria-hidden>·</span>
          <Link to="/settings/stores" className="underline-offset-4 hover:underline">
            App Store: {appStoreNames[driver]}
          </Link>
        </>
      )}
      {engineStores(status.data).map((s) => (
        <Fragment key={s.name}>
          <span aria-hidden>·</span>
          <Link to="/settings/stores" className="underline-offset-4 hover:underline">
            {s.name}: {s.engine}
          </Link>
        </Fragment>
      ))}
    </footer>
  )
}

export function AppLayout() {
  const { pathname } = useLocation()
  const meta = routeMeta(pathname)
  const hasFilters = meta.filters.exporter || meta.filters.timeRange
  const sidebar = useSidebarOpen()
  const { unreachable } = useConnection()
  // On <html>, so menus and dialogs, which render outside this tree, take the page's colour too.
  useEffect(() => {
    document.documentElement.dataset.area = meta.area
  }, [meta.area])

  return (
    <SidebarProvider {...sidebar}>
      <AppSidebar />
      {/* min-w-0: a wide table scrolls in its own box rather than widening the page. */}
      <SidebarInset className="min-w-0">
        {/* On phones the filters move to a second row, so nothing is pushed off-screen. */}
        <header className="flex shrink-0 flex-wrap items-center gap-x-2 gap-y-2 border-b px-4 py-2.5 sm:min-h-14">
          <SidebarTrigger className="-ml-1" />
          <SearchBox />
          <div className="flex-1" />
          {hasFilters && (
            <div className="order-last flex w-full items-center gap-2 sm:order-none sm:w-auto">
              {meta.filters.exporter && <ExporterPicker />}
              {meta.filters.timeRange && <TimeRangePicker />}
            </div>
          )}
          <div className="flex items-center gap-1">
            <ConnectionPill />
            <ServerStatus />
            <ModeToggle />
            <UserMenu />
          </div>
        </header>
        <main className="flex-1 p-4 md:p-6">
          <StatusBanners />
          {/* The numbers are old while Flowmon can't be reached: kept and readable, but toned down. */}
          <div className={cn(unreachable && "stale")}>
            <Outlet />
          </div>
        </main>
        <AppFooter />
      </SidebarInset>
    </SidebarProvider>
  )
}
