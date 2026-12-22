import { describe, expect, it } from "vitest"

import { addressPath, aroundSearch, flowLogQuery, flowsAround, hostAround, logsWindowSubject, logsWith, mentionsLink } from "@/lib/log-links"
import { emptyView, type LogLine } from "@/lib/logs"

describe("links from a log line", () => {
  const at = "2026-12-08T10:00:00.000Z"

  it("opens a Local Host's page or a Remote IP's, by where the address lives", () => {
    expect(addressPath({ address: "192.168.88.20", local: true })).toBe("/hosts/192.168.88.20")
    expect(addressPath({ address: "198.51.100.7", local: false })).toBe("/remote/198.51.100.7")
  })

  it("opens the Flow Explorer on ten minutes either side of the line", () => {
    const remote = flowsAround({ address: "198.51.100.7", local: false }, at)
    expect(remote.pathname).toBe("/flows")
    const p = new URLSearchParams(remote.search)
    expect(p.get("remote")).toBe("198.51.100.7")
    expect(p.has("host")).toBe(false)
    expect(p.get("from")).toBe("2026-12-08T09:50:00Z")
    expect(p.get("to")).toBe("2026-12-08T10:10:00Z")
    expect(new URLSearchParams(flowsAround({ address: "192.168.88.20", local: true }, at).search).get("host")).toBe("192.168.88.20")
  })

  it("never carries the Logs page's own filters into the Flow Explorer", () => {
    expect(aroundSearch(at)).not.toContain("severity")
    expect(flowsAround({ address: "198.51.100.7", local: false }, at).search).not.toContain("q=")
  })

  it("opens Logs on the lines that mention an address, at a time when it has one", () => {
    const p = new URLSearchParams(mentionsLink("198.51.100.7", at).search)
    expect(p.get("mention")).toBe("198.51.100.7")
    expect(p.get("from")).toBe("2026-12-08T09:50:00Z")
    expect(new URLSearchParams(mentionsLink("198.51.100.7").search).has("from")).toBe(false)
  })

  it("opens Logs on a Device and keeps the page's time range", () => {
    const link = logsWith({ device: "02:00:5e:00:00:20" }, "?range=6h&exporter=192.0.2.1")
    expect(link.pathname).toBe("/logs")
    const p = new URLSearchParams(link.search)
    expect(p.get("device")).toBe("02:00:5e:00:00:20")
    expect(p.get("range")).toBe("6h")
    expect(p.get("exporter")).toBe("192.0.2.1")
  })

  it("asks for the lines of a Flow's host across the Flow with a minute of slack", () => {
    const q = flowLogQuery("192.168.88.20", "2026-12-08T10:00:00Z", "2026-12-08T10:00:30Z")
    expect(q.get("address")).toBe("192.168.88.20")
    expect(q.get("from")).toBe("2026-12-08T09:59:00.000Z")
    expect(q.get("to")).toBe("2026-12-08T10:01:31.000Z")
  })
})

describe("a line's context and a window's subject on Logs", () => {
  const line: LogLine = { time: "2026-12-08T10:00:00Z", received: "2026-12-08T10:00:00Z", source: "ds", sender: "192.0.2.5", host: "edge", app: "sshd", severity: 6, severityName: "info", message: "m" }

  it("opens the line's host, else its Data Source, two minutes either side, on the page it is on", () => {
    const host = hostAround(line, "/logs")
    expect(host.pathname).toBe("/logs")
    expect(Object.fromEntries(new URLSearchParams(host.search))).toEqual({ from: "2026-12-08T09:58:00Z", to: "2026-12-08T10:02:00Z", host: "edge" })
    expect(new URLSearchParams(hostAround({ ...line, host: "" }, "/logs").search).get("source")).toBe("ds")
    // Flowmon's own lines are shown only when asked for, so a link from one asks.
    const own = new URLSearchParams(hostAround({ ...line, source: "flowmon" }, "/settings/diagnostics").search)
    expect(own.get("own")).toBe("1")
  })

  it("is the Device or address lines come from, else the address they name, else everything", () => {
    const named = [{ ...line, ips: [{ field: "remote", address: "192.0.2.9", local: true }] }]
    expect(logsWindowSubject({ ...emptyView, device: "02:00:5e:00:00:20", address: "192.0.2.5" }, [])).toEqual({ kind: "host", host: "device:02:00:5e:00:00:20" })
    expect(logsWindowSubject({ ...emptyView, address: "192.0.2.5" }, [])).toEqual({ kind: "host", host: "192.0.2.5" })
    expect(logsWindowSubject({ ...emptyView, mention: "192.0.2.9" }, named)).toEqual({ kind: "address", address: "192.0.2.9", local: true })
    expect(logsWindowSubject({ ...emptyView, mention: "198.51.100.7" }, named)).toEqual({ kind: "address", address: "198.51.100.7", local: false })
    expect(logsWindowSubject({ ...emptyView, host: "edge" }, named)).toEqual({ kind: "all" })
  })
})
