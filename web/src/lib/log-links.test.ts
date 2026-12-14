import { describe, expect, it } from "vitest"

import { addressPath, aroundSearch, flowLogQuery, flowsAround, logsWith, mentionsLink } from "@/lib/log-links"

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
