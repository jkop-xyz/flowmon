import { keepPreviousData, useQuery } from "@tanstack/react-query"
import { X } from "lucide-react"
import { useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type RefObject } from "react"
import { Link, useLocation } from "react-router"

import { NamedHost, NamedRemote } from "@/components/named"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { useDebounced } from "@/hooks/use-debounced"
import { fetchHostPeers, fetchLogStore, fetchSources, fetchTop } from "@/lib/api"
import type { Selection } from "@/lib/chart-selection"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatWindow } from "@/lib/format"
import { cn } from "@/lib/utils"
import { sourcesKey } from "@/lib/sources"
import { pivotSearch } from "@/lib/tabs"
import { groupPeers } from "@/lib/talked-to"
import { useTimeRange, windowKey, windowSearch } from "@/lib/time-range"
import { windowPivots, type WindowSubject } from "@/lib/window-pivots"
import type { SeriesPeak } from "@/lib/window-selection"
import { peakSentence } from "@/lib/window-selection"

const pivotClass = "text-sm underline-offset-4 hover:underline"

/** How long the window must hold still before the popover asks who moved most in it, so arrow keys don't each ask. */
const settleMs = 300

/**
 * Who moved most traffic in the window, from the Flows already ranked by the Top lists: the busiest Local Host
 * and Remote IP of the network, or the busiest Peer of a host. One light query each, once the window holds still.
 * Their links open on the window.
 */
function TopTalker({ subject, window }: { subject: WindowSubject; window: Selection }) {
  const { exporter } = useExporterFilter()
  const location = useLocation()
  const key = useDebounced(windowKey(new Date(window.from), new Date(window.to)), settleMs)
  const [from, to] = key.split("/").map((t) => new Date(t))
  const range = { from: from!, to: to!, exporter }
  const search = windowSearch(pivotSearch(location.search), range.from, range.to)
  const network = subject.kind === "network"
  const hosts = useQuery({
    queryKey: ["window-top", "hosts", key, exporter],
    queryFn: ({ signal }) => fetchTop("hosts", range, signal, 1, { internet: true }),
    enabled: network,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
  const remotes = useQuery({
    queryKey: ["window-top", "remotes", key, exporter],
    queryFn: ({ signal }) => fetchTop("remotes", range, signal, 1, { internet: true }),
    enabled: network,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
  const host = subject.kind === "host" ? subject.host : ""
  // The same query as the Talked to table, so zooming to this window finds it loaded.
  const peers = useQuery({
    queryKey: ["host-peers", host, key, exporter],
    queryFn: ({ signal }) => fetchHostPeers(host, range, signal),
    enabled: host !== "",
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
  // An answer for the window before stays up, dimmed, until this one's arrives.
  const line = cn(
    "flex min-w-0 flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground",
    (hosts.isPlaceholderData || remotes.isPlaceholderData || peers.isPlaceholderData) && "stale opacity-60",
  )
  if (network) {
    const h = hosts.data?.result.items[0]
    const r = remotes.data?.result.items[0]
    if (!h?.host) return null
    return (
      <p className={line}>
        Mostly <NamedHost address={h.host} tight search={search} className="inline-flex text-foreground" />
        {r?.remoteIp && (
          <>
            <span aria-hidden>→</span>
            <span className="sr-only">to</span>
            <NamedRemote address={r.remoteIp} tight search={search} className="inline-flex text-foreground" />
          </>
        )}
      </p>
    )
  }
  const top = peers.data ? groupPeers(peers.data.result.items, "peer")[0] : undefined
  if (!top?.peer) return null
  return (
    <p className={line}>
      Mostly with{" "}
      {top.kind === "local" ? (
        <NamedHost address={top.peer} tight search={search} className="inline-flex text-foreground" />
      ) : (
        <NamedRemote address={top.peer} tight search={search} className="inline-flex text-foreground" />
      )}
    </p>
  )
}

/**
 * What to do with a window picked on a time chart: zoom every card to it, or open Flows, Logs or DNS on it.
 * It sits inside the chart's box (its parent element), so Tab from the chart reaches it, and Escape returns
 * focus there. A press outside `boundary` closes it and keeps the window (`onDismiss`); Escape and the Clear
 * button clear the window (`onClear`). `clearButton` is false where the page shows its own. `format` reads the
 * `peaks`. The Logs pivot needs logs:read and a Log Store, the DNS pivot a DNS Data Source.
 */
export function WindowPopover({
  window: w,
  subject,
  peaks,
  format,
  style,
  boundary,
  onDismiss,
  onClear,
  clearButton = true,
}: {
  window: Selection
  subject: WindowSubject
  peaks: SeriesPeak[]
  format: (v: number) => string
  style?: CSSProperties
  boundary: RefObject<HTMLElement | null>
  onDismiss: () => void
  onClear: () => void
  clearButton?: boolean
}) {
  const { setWindow } = useTimeRange()
  const { search, pathname } = useLocation()
  const ref = useRef<HTMLDivElement>(null)
  const from = new Date(w.from)
  const to = new Date(w.to)
  const pivots = windowPivots(subject, from, to, search, pathname)
  const canLogs = useCan("logs:read")
  const logStore = useQuery({
    queryKey: ["log-store"],
    queryFn: ({ signal }) => fetchLogStore(signal),
    enabled: canLogs && pivots.logs !== undefined,
    staleTime: 60_000,
    retry: false,
  })
  // The Sources page's own query, which most pages have loaded already.
  const sources = useQuery({
    queryKey: sourcesKey,
    queryFn: ({ signal }) => fetchSources(signal),
    enabled: pivots.dns !== undefined,
    staleTime: 60_000,
  })
  const showLogs = canLogs && logStore.isSuccess
  const showDNS = !!sources.data?.sources.some((s) => s.kind === "adguard")
  const [now] = useState(() => new Date())
  const words = formatWindow(from, to, undefined, now)
  const chart = () => ref.current?.parentElement

  useEffect(() => {
    const press = (e: Event) => {
      const box = boundary.current
      if (box && e.target instanceof Node && !box.contains(e.target)) onDismiss()
    }
    document.addEventListener("pointerdown", press)
    return () => document.removeEventListener("pointerdown", press)
  })

  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    // The chart's own keys (arrows move the selection) are not for what is in here.
    e.stopPropagation()
    if (e.key !== "Escape") return
    onClear()
    chart()?.focus()
  }

  return (
    <div
      ref={ref}
      role="group"
      aria-label={`Selected window, ${words}`}
      style={style}
      onKeyDown={keys}
      // A touch on the popover must not be taken for a tap that selects.
      onPointerDown={(e) => e.stopPropagation()}
      onPointerUp={(e) => e.stopPropagation()}
      className="relative mt-2 flex flex-col gap-2 rounded-lg bg-popover p-3 text-popover-foreground shadow-md ring-1 ring-foreground/10 sm:absolute sm:top-2 sm:left-(--popover-left) sm:z-20 sm:mt-0 sm:w-(--popover-width)"
    >
      <div className={clearButton ? "min-w-0 pr-7" : "min-w-0"}>
        <p className="text-sm font-medium tabular-nums">{words}</p>
        <p className="text-xs text-muted-foreground tabular-nums">{peakSentence(peaks, format)}</p>
      </div>
      <Button
        size="sm"
        onClick={() => {
          chart()?.focus()
          setWindow(from, to)
        }}
      >
        Zoom everything to this window
      </Button>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <Link to={pivots.flows} className={pivotClass}>
          Flows
        </Link>
        {showLogs && pivots.logs && (
          <Link to={pivots.logs} className={pivotClass}>
            Logs
          </Link>
        )}
        {showDNS && pivots.dns && (
          <Link to={pivots.dns} className={pivotClass}>
            DNS
          </Link>
        )}
      </div>
      <TopTalker subject={subject} window={w} />
      {/* Last in the tab order, after what can be done with the window, though it sits at the top. */}
      {clearButton && (
        <Button
          size="icon-xs"
          variant="ghost"
          aria-label="Clear the selection"
          title="Clear (Esc)"
          className="absolute top-2 right-2"
          onClick={() => {
            onClear()
            chart()?.focus()
          }}
        >
          <X />
        </Button>
      )}
    </div>
  )
}
