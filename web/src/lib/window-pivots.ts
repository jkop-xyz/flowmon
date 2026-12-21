import { hostPath } from "@/lib/hosts"
import { logsWith } from "@/lib/log-links"
import type { LogView } from "@/lib/logs"
import { pivotSearch, tabParam } from "@/lib/tabs"
import { subjectParams } from "@/lib/talked-to"
import { windowSearch } from "@/lib/time-range"

/** What a chart's page is about, so a window picked on it opens other pages on the same thing. */
export type WindowSubject =
  /** Nothing narrower than the window: the pivots carry only it. */
  | { kind: "all" }
  /** The whole network's traffic: the same pivots, and the popover names who moved most in the window. */
  | { kind: "network" }
  /** A Local Host, or a Device as "device:<mac>". */
  | { kind: "host"; host: string }
  /** A name and the names under it. */
  | { kind: "domain"; domain: string }
  /** An address, such as a Remote IP or one a log line names; `local` is whether it is a Local Host's. */
  | { kind: "address"; address: string; local: boolean }
  /** A device that sends Flows and logs, such as a router: Flows from its Exporter (when it has one), and the lines from its address. */
  | { kind: "exporter"; exporter?: string; address: string }

type To = { pathname: string; search: string }

/** Each pivot is left out when its page is the one showing, or has nothing to say about the subject. */
export type WindowPivots = { flows: To; logs?: To; dns?: To }

/** The page a host (or "device:<mac>") has, which is where its DNS tab is. */
const subjectPage = (host: string) =>
  host.startsWith("device:") ? `/devices/${encodeURIComponent(host.slice("device:".length))}` : hostPath(host)

/**
 * Where the pivots of a window go: the Flow Explorer, the Logs and the DNS of the same window and subject. The
 * page's own `tab` and `by` are dropped, but the time range's other settings (the Exporter) go on. DNS for a host
 * is its own DNS tab; for the whole network it is the DNS page. Each of Logs and DNS is left out on its own page.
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
  let logs: Partial<LogView> = {}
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
    case "address":
      flows.set(subject.local ? "host" : "remote", subject.address)
      logs = { mention: subject.address }
      if (subject.local) {
        const params = new URLSearchParams(base)
        params.set(tabParam, "dns")
        dns = { pathname: hostPath(subject.address), search: `?${params}` }
      } else dns = undefined
      break
    case "exporter":
      if (subject.exporter) flows.set("exporter", subject.exporter)
      logs = { address: subject.address }
      dns = undefined
      break
    case "all":
    case "network":
      break
  }
  return {
    flows: { pathname: "/flows", search: `?${flows}` },
    logs: pathname.startsWith("/logs") ? undefined : logsWith(logs, base),
    dns,
  }
}
