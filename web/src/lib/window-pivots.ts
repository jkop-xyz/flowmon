import { hostPath } from "@/lib/hosts"
import { logsWith } from "@/lib/log-links"
import { pivotSearch, tabParam } from "@/lib/tabs"
import { subjectParams } from "@/lib/talked-to"
import { windowSearch } from "@/lib/time-range"

/** What a chart's page is about, so a window picked on it opens other pages on the same thing. */
export type WindowSubject =
  /** The whole network, or one device's counters: the pivots carry only the window. `talkers` ranks hosts in the window (Flows). */
  | { kind: "all"; talkers?: boolean }
  /** A Local Host, or a Device as "device:<mac>". */
  | { kind: "host"; host: string }
  /** A name and the names under it. */
  | { kind: "domain"; domain: string }

type To = { pathname: string; search: string }

export type WindowPivots = { flows: To; logs: To; dns?: To }

/** The page a host (or "device:<mac>") has, which is where its DNS tab is. */
const subjectPage = (host: string) =>
  host.startsWith("device:") ? `/devices/${encodeURIComponent(host.slice("device:".length))}` : hostPath(host)

/**
 * Where the pivots of a window go: the Flow Explorer, the Logs and the DNS of the same window and subject. The
 * page's own `tab` and `by` are dropped, but the time range's other settings (the Exporter) go on. DNS for a host
 * is its own DNS tab; for the whole network it is the DNS page, which is left out on a DNS page.
 */
export function windowPivots(
  subject: WindowSubject,
  from: Date,
  to: Date,
  search: string,
  pathname: string,
): WindowPivots {
  const base = windowSearch(pivotSearch(search), from, to)
  const flows = new URLSearchParams(base)
  let logs = {}
  let dns: To | undefined = pathname.startsWith("/dns") ? undefined : { pathname: "/dns", search: base }
  switch (subject.kind) {
    case "host": {
      const [key, value] = subjectParams(subject.host)
      flows.set(key, value)
      // A prefix of Local Hosts has no one address to take lines from.
      logs = key === "device" ? { device: value } : value.includes("/") ? {} : { address: value }
      const params = new URLSearchParams(base)
      params.set(tabParam, "dns")
      dns = { pathname: subjectPage(subject.host), search: `?${params}` }
      break
    }
    case "domain":
      flows.set("domain", subject.domain)
      logs = { q: subject.domain }
      dns = undefined
      break
    case "all":
      break
  }
  return { flows: { pathname: "/flows", search: `?${flows}` }, logs: logsWith(logs, base), dns }
}
