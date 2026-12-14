import { emptyView, withLogView, type LogIP, type LogView } from "@/lib/logs"
import { windowSearch } from "@/lib/time-range"

/** How far either side of a line's time the Flows and pages it links to look. */
export const AROUND_LINE_MS = 10 * 60_000

/** The page of an address: its Local Host page, or its Remote IP page. */
export function addressPath(ip: Pick<LogIP, "address" | "local">): string {
  return ip.local ? `/hosts/${ip.address}` : `/remote/${ip.address}`
}

/** `?from=&to=` around a moment, for a page that should open on the time of a line. */
export function aroundSearch(iso: string, spanMs = AROUND_LINE_MS): string {
  const t = new Date(iso).getTime()
  return windowSearch("", new Date(t - spanMs), new Date(t + spanMs))
}

/** The Flow Explorer on an address, around a line's time. A Local Host's Flows are filtered by host, a Remote IP's by remote. */
export function flowsAround(ip: Pick<LogIP, "address" | "local">, iso: string): { pathname: string; search: string } {
  const params = new URLSearchParams(aroundSearch(iso))
  params.set(ip.local ? "host" : "remote", ip.address)
  return { pathname: "/flows", search: `?${params}` }
}

/** The Logs page with a filter, keeping the time range and Exporter in `search`. */
export function logsWith(filter: Partial<LogView>, search = ""): { pathname: string; search: string } {
  const params = withLogView(new URLSearchParams(search), { ...emptyView, ...filter })
  return { pathname: "/logs", search: `?${params}` }
}

/** The Logs page on the lines that name an address, around a time when one is given. */
export function mentionsLink(address: string, iso?: string): { pathname: string; search: string } {
  return logsWith({ mention: address }, iso ? aroundSearch(iso) : "")
}

/**
 * What to ask the log API for "Log lines from this host at this time" on a Flow: lines
 * from the Local Host's address, or its Device, across the Flow's span with a minute of slack.
 */
export function flowLogQuery(localHost: string, startISO: string, endISO: string): URLSearchParams {
  const slack = 60_000
  return new URLSearchParams({
    address: localHost,
    from: new Date(new Date(startISO).getTime() - slack).toISOString(),
    to: new Date(new Date(endISO).getTime() + slack + 1000).toISOString(),
  })
}
