import { useQuery } from "@tanstack/react-query"
import { X } from "lucide-react"
import { useEffect, useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode } from "react"
import { Link, useLocation } from "react-router"

import { NamedHost, NamedRemote } from "@/components/named"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { fetchHostPeers, fetchLogStore, fetchTop } from "@/lib/api"
import type { Selection } from "@/lib/chart-selection"
import { useDNS } from "@/lib/dns"
import { useExporterFilter } from "@/lib/exporter-filter"
import { formatWindow } from "@/lib/format"
import { cn } from "@/lib/utils"
import { groupPeers } from "@/lib/talked-to"
import { useTimeRange, windowKey } from "@/lib/time-range"
import { windowPivots, type WindowSubject } from "@/lib/window-pivots"
import type { SeriesPeak } from "@/lib/window-selection"
import { peakSentence } from "@/lib/window-selection"

const pivotClass = "text-sm underline-offset-4 hover:underline"

/**
 * Who moved most traffic in the window, from the Flows already ranked by the Top lists: the busiest Local Host
 * and Remote IP of the network, or the busiest Peer of a host. One light query each, only once a window is picked.
 */
function TopTalker({ subject, window }: { subject: WindowSubject; window: Selection }) {
  const { exporter } = useExporterFilter()
  const range = { from: new Date(window.from), to: new Date(window.to), exporter }
  const key = windowKey(range.from, range.to)
  const network = subject.kind === "network"
  const hosts = useQuery({
    queryKey: ["window-top", "hosts", key, exporter],
    queryFn: ({ signal }) => fetchTop("hosts", range, signal, 1, { internet: true }),
    enabled: network,
    staleTime: 60_000,
  })
  const remotes = useQuery({
    queryKey: ["window-top", "remotes", key, exporter],
    queryFn: ({ signal }) => fetchTop("remotes", range, signal, 1, { internet: true }),
    enabled: network,
    staleTime: 60_000,
  })
  const host = subject.kind === "host" ? subject.host : ""
  // The same query as the Talked to table, so zooming to this window finds it loaded.
  const peers = useQuery({
    queryKey: ["host-peers", host, key, exporter],
    queryFn: ({ signal }) => fetchHostPeers(host, range, signal),
    enabled: host !== "",
    staleTime: 60_000,
  })
  if (network) {
    const h = hosts.data?.result.items[0]
    const r = remotes.data?.result.items[0]
    if (!h?.host) return null
    return (
      <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground">
        Mostly <NamedHost address={h.host} tight className="inline-flex text-foreground" />
        {r?.remoteIp && (
          <>
            <span aria-hidden>→</span>
            <span className="sr-only">to</span>
            <NamedRemote address={r.remoteIp} tight className="inline-flex text-foreground" />
          </>
        )}
      </p>
    )
  }
  const top = peers.data ? groupPeers(peers.data.result.items, "peer")[0] : undefined
  if (!top?.peer) return null
  return (
    <p className="flex min-w-0 flex-wrap items-center gap-x-1.5 text-xs text-muted-foreground">
      Mostly with{" "}
      {top.kind === "local" ? (
        <NamedHost address={top.peer} tight className="inline-flex text-foreground" />
      ) : (
        <NamedRemote address={top.peer} tight className="inline-flex text-foreground" />
      )}
    </p>
  )
}

/**
 * What to do with a window picked on a time chart: zoom every card to it, or open Flows, Logs or DNS on it.
 * It sits inside the chart's box (its parent element), so Tab from the chart reaches it. Escape and a press
 * outside that box close it, with `onClose` clearing the selection; Escape also returns focus to the chart.
 * `format` reads the `peaks`. The Logs pivot needs logs:read and a Log Store, the DNS pivot some DNS data.
 */
export function WindowPopover({
  window: w,
  subject,
  peaks,
  format,
  style,
  onClose,
  children,
}: {
  window: Selection
  subject: WindowSubject
  peaks: SeriesPeak[]
  format: (v: number) => string
  style?: CSSProperties
  onClose: () => void
  /** More facts under the peak, such as what a chart's own page adds. */
  children?: ReactNode
}) {
  const { setWindow } = useTimeRange()
  const { search, pathname } = useLocation()
  const ref = useRef<HTMLDivElement>(null)
  const canLogs = useCan("logs:read")
  const logStore = useQuery({
    queryKey: ["log-store"],
    queryFn: ({ signal }) => fetchLogStore(signal),
    enabled: canLogs,
    staleTime: 60_000,
    retry: false,
  })
  const dns = useDNS(
    subject.kind === "host" ? { host: subject.host } : subject.kind === "domain" ? { domain: subject.domain } : {},
  )
  const from = new Date(w.from)
  const to = new Date(w.to)
  const pivots = windowPivots(subject, from, to, search, pathname)
  const showLogs = canLogs && logStore.isSuccess && pivots.logs !== undefined
  const showDNS = pivots.dns !== undefined && !!dns.data && (dns.data.dnsSources > 0 || dns.data.result.queries > 0)
  const [now] = useState(() => new Date())
  const words = formatWindow(from, to, undefined, now)
  const chart = () => ref.current?.parentElement
  // The click that ends a tap or a click on the chart lands wherever the popover has just appeared, so
  // it takes no press until that click has passed.
  const [armed, setArmed] = useState(false)
  useEffect(() => {
    const id = setTimeout(() => setArmed(true), 400)
    return () => clearTimeout(id)
  }, [])

  useEffect(() => {
    const press = (e: Event) => {
      const box = chart()
      if (box && e.target instanceof Node && !box.contains(e.target)) onClose()
    }
    document.addEventListener("pointerdown", press)
    return () => document.removeEventListener("pointerdown", press)
  })

  const keys = (e: KeyboardEvent<HTMLDivElement>) => {
    // The chart's own keys (arrows move the selection) are not for what is in here.
    e.stopPropagation()
    if (e.key !== "Escape") return
    onClose()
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
      className={cn(
        "mt-2 flex flex-col gap-2 sm:absolute sm:top-2 sm:left-(--popover-left) sm:z-20 sm:mt-0 sm:w-(--popover-width) rounded-lg bg-popover p-3 text-popover-foreground shadow-md ring-1 ring-foreground/10",
        !armed && "pointer-events-none",
      )}
    >
      <div className="flex items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="text-sm font-medium tabular-nums">{words}</p>
          <p className="text-xs text-muted-foreground tabular-nums">{peakSentence(peaks, format)}</p>
        </div>
        <Button
          size="icon-xs"
          variant="ghost"
          aria-label="Clear the selection"
          title="Clear (Esc)"
          onClick={() => {
            onClose()
            chart()?.focus()
          }}
        >
          <X />
        </Button>
      </div>
      <TopTalker subject={subject} window={w} />
      {children}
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
    </div>
  )
}
