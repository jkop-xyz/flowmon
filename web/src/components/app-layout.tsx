import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Fragment, useEffect, useRef, useState } from "react"
import { Link, Outlet, useLocation, useNavigationType } from "react-router"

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
import { useJustSignedIn } from "@/hooks/use-just-signed-in"
import { PageSubjectContext } from "@/hooks/use-page-subject"
import { healthKey } from "@/lib/connection"
import { useSidebarOpen } from "@/hooks/use-sidebar-open"
import { appStoreNames, fetchHealth, fetchStatus } from "@/lib/api"
import { engineStores } from "@/lib/stores"
import { documentTitle, routeMeta } from "@/lib/navigation"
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
          <Link to="/settings#app-store" className="underline-offset-4 hover:underline">
            App Store: {appStoreNames[driver]}
          </Link>
        </>
      )}
      {engineStores(status.data).map((s) => (
        <Fragment key={s.name}>
          <span aria-hidden>·</span>
          <Link to={`/settings#${s.name === "Log Store" ? "log-store" : "flow-store"}`} className="underline-offset-4 hover:underline">
            {s.name}: {s.engine}
          </Link>
        </Fragment>
      ))}
    </footer>
  )
}

/**
 * After a route change focus moves to the page's heading, so a screen reader announces where it
 * is and the next Tab starts at the page, not at the link just followed. Not on the first load,
 * not when only the query string or anchor changes, and not when a redirect replaces the address
 * (the heading of the page it lands on gets the focus, once it renders). Right after a sign-in
 * it does too, since the form that had focus is gone. Focus that is still on
 * something in the page after the change, a tab or a sub-page link that stays mounted, is where
 * the user is, so it stays. A link to an anchor leaves the scroll and the focus to the page.
 */
function useFocusPageHeading(main: React.RefObject<HTMLElement | null>) {
  const { pathname, hash } = useLocation()
  const type = useNavigationType()
  const was = useRef(pathname)
  const pending = useRef(useJustSignedIn())
  useEffect(() => {
    if (pathname !== was.current) {
      was.current = pathname
      if (type !== "REPLACE") pending.current = true
    }
    if (!pending.current) return
    const page = main.current
    const heading = page?.querySelector("h1")
    if (!page || !heading) return
    pending.current = false
    if (hash || page.contains(document.activeElement)) return
    heading.focus({ preventScroll: true })
  }, [main, pathname, hash, type])
}

export function AppLayout() {
  const { pathname } = useLocation()
  const [subject, setSubject] = useState<string>()
  const main = useRef<HTMLElement>(null)
  useFocusPageHeading(main)
  const title = documentTitle(pathname, subject)
  useEffect(() => {
    document.title = title
  }, [title])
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
      <a
        href="#main"
        onClick={(e) => {
          e.preventDefault()
          main.current?.focus()
        }}
        className="sr-only focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:rounded-md focus:bg-background focus:px-3 focus:py-2 focus:text-sm focus:font-medium focus:text-foreground focus:shadow-md"
      >
        Skip to content
      </a>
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
        <main id="main" ref={main} tabIndex={-1} className="flex-1 p-4 outline-none md:p-6">
          <StatusBanners />
          {/* The numbers are old while Flowmon can't be reached: kept and readable, but toned down. */}
          <PageSubjectContext value={setSubject}>
            <div className={cn(unreachable && "stale")}>
              <Outlet />
            </div>
          </PageSubjectContext>
        </main>
        <AppFooter />
      </SidebarInset>
    </SidebarProvider>
  )
}
