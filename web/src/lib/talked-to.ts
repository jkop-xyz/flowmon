import { useQuery } from "@tanstack/react-query"

import { fetchHostPeers, type HostPeers, type PeerRow } from "@/lib/api"
import { formatNumber } from "@/lib/format"
import { useExporterFilter } from "@/lib/exporter-filter"
import { logsWith } from "@/lib/log-links"
import { resolveRange, useTimeRange } from "@/lib/time-range"

/**
 * What a Local Host or Device talked to, for its Talked to table (issue 311). The window comes from
 * `useTimeRange()` here and nowhere else in the table, so the chart selection of issue 309, which sets
 * `?from=&to=` through `setWindow`, moves the table with no change.
 */
export function useHostPeers(host: string) {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  return useQuery({
    queryKey: ["host-peers", host, range.value, exporter],
    queryFn: ({ signal }) => fetchHostPeers(host, { ...resolveRange(range), exporter }, signal),
    refetchInterval: 60_000,
    // dimmed by the Talked to card (its `refreshing`)
    placeholderData: (previous) => previous,
  })
}

export type GroupBy = "peer" | "service"

/** The rows for one Peer, or one service, with what is under them. */
export type PeerGroup = {
  key: string
  /** Peer rows: the Peer, and its kind. */
  peer?: string
  kind?: PeerRow["kind"]
  country?: string
  /** Service rows: the service. */
  protocol?: number
  servicePort?: number
  receivedBytes: number
  sentBytes: number
  totalBytes: number
  estimatedBytes: number
  /** The (Peer, service) rows it adds up, busiest first. */
  rows: PeerRow[]
}

const busiest = (a: { totalBytes: number }, b: { totalBytes: number }) => b.totalBytes - a.totalBytes

/** The rows added up per Peer or per service, busiest first. */
export function groupPeers(rows: readonly PeerRow[], by: GroupBy): PeerGroup[] {
  const groups = new Map<string, PeerGroup>()
  for (const r of rows) {
    const key = by === "peer" ? `${r.kind}/${r.peer}` : `${r.protocol}/${r.servicePort}`
    let g = groups.get(key)
    if (!g) {
      g =
        by === "peer"
          ? {
              key,
              peer: r.peer,
              kind: r.kind,
              country: r.country,
              receivedBytes: 0,
              sentBytes: 0,
              totalBytes: 0,
              estimatedBytes: 0,
              rows: [],
            }
          : {
              key,
              protocol: r.protocol,
              servicePort: r.servicePort,
              receivedBytes: 0,
              sentBytes: 0,
              totalBytes: 0,
              estimatedBytes: 0,
              rows: [],
            }
      groups.set(key, g)
    }
    g.receivedBytes += r.receivedBytes
    g.sentBytes += r.sentBytes
    g.totalBytes += r.totalBytes
    g.estimatedBytes += r.estimatedBytes ?? 0
    g.rows.push(r)
  }
  const out = [...groups.values()]
  for (const g of out) g.rows.sort(busiest)
  return out.sort(busiest)
}

/** How many different Peers the rows name. */
export const peerCount = (rows: readonly PeerRow[]) => new Set(rows.map((r) => `${r.kind}/${r.peer}`)).size

/** The Talked to tab's count: how many different Peers, with a "+" when quieter rows were left out. */
export function talkedToCount(result: HostPeers | undefined): string {
  if (!result) return ""
  return `${formatNumber(peerCount(result.items))}${result.truncated ? "+" : ""}`
}

/** The page's query string without what only this page reads (its tab, how Talked to is grouped), for a link to another page. */
export function pivotSearch(search: string): string {
  const params = new URLSearchParams(search)
  params.delete("tab")
  params.delete("by")
  const text = params.toString()
  return text ? `?${text}` : ""
}

/** A host parameter as the Flow Explorer filters it: "device:<mac>" is `device`, the rest `host`. */
function subjectParams(host: string): [string, string] {
  return host.startsWith("device:") ? ["device", host.slice("device:".length)] : ["host", host]
}

/** An IPv6 prefix of Local Peers can't be a Remote filter (it takes an address or an IPv4 network). */
export const canFilterByPeer = (peer: string) => !(peer.includes("/") && peer.includes(":"))

/** The Flow Explorer on exactly what a row adds up: the host (or Device) with the Peer, or with the service. */
export function flowsPivot(host: string, group: PeerGroup, search: string): { pathname: string; search: string } {
  const params = new URLSearchParams(pivotSearch(search))
  const [key, value] = subjectParams(host)
  params.set(key, value)
  if (group.peer !== undefined) params.set("remote", group.peer)
  else if (group.servicePort) {
    params.set("port", String(group.servicePort))
    params.set("protocol", String(group.protocol ?? 0))
  }
  return { pathname: "/flows", search: `?${params}` }
}

/** The Logs on the lines from the host (or Device) that mention the Peer. */
export function logsPivot(host: string, peer: string, search: string): { pathname: string; search: string } {
  const [key, value] = subjectParams(host)
  // A prefix of Local Hosts has no one address to take lines from: the Peer's mentions say enough.
  const from = key === "device" ? { device: value } : value.includes("/") ? {} : { address: value }
  return logsWith({ ...from, mention: peer }, pivotSearch(search))
}
