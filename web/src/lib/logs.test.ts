import { describe, expect, it } from "vitest"

import { deviceTitle, emptyView, histogramPoints, isFiltered, logQuery, logsApi, logTailURL, matchOutsideMessage, parseLogView, systemLogsApi, toJSONL, withLogView, type LogLine, type LogView } from "@/lib/logs"

describe("log view in the URL", () => {
  const view: LogView = {
    anywhere: "app password",
    q: "auth failed",
    regex: "",
    severity: "warning",
    source: "ds-otlp",
    host: "mail-1",
    app: "",
    unit: "stalwart.service",
    container: "",
    fields: ["remoteIp=192.0.2.7", "listener=smtp"],
    trace: "",
    device: "02:00:5e:00:00:20",
    address: "192.168.88.20",
    mention: "198.51.100.7",
    group: "unit",
    session: "ab12",
    own: true,
  }

  it("round-trips through the URL", () => {
    expect(parseLogView(withLogView(new URLSearchParams(), view))).toEqual(view)
    expect(parseLogView(withLogView(new URLSearchParams(), emptyView))).toEqual(emptyView)
  })

  it("keeps the time range and drops filters that are cleared", () => {
    const params = new URLSearchParams("range=6h&host=old&field=a=b")
    const next = withLogView(params, { ...emptyView, unit: "x.service" })
    expect(next.get("range")).toBe("6h")
    expect(next.has("host")).toBe(false)
    expect(next.has("field")).toBe(false)
    expect(next.get("unit")).toBe("x.service")
  })

  it("ignores values it can't use", () => {
    const v = parseLogView(new URLSearchParams("severity=loud&group=host&field=novalue&field==x&field=a=b"))
    expect(v.severity).toBe("")
    expect(v.group).toBe("")
    expect(v.fields).toEqual(["a=b"])
  })

  it("keeps a field value that holds an equals sign", () => {
    const v = parseLogView(withLogView(new URLSearchParams(), { ...emptyView, fields: ["url=/a?b=c"] }))
    expect(v.fields).toEqual(["url=/a?b=c"])
  })

  it("says whether a filter narrows the view, not grouping or a Session", () => {
    expect(isFiltered(emptyView)).toBe(false)
    expect(isFiltered({ ...emptyView, group: "app", session: "x" })).toBe(false)
    expect(isFiltered({ ...emptyView, fields: ["a=b"] })).toBe(true)
    expect(isFiltered({ ...emptyView, severity: "error" })).toBe(true)
  })
})

describe("log search query", () => {
  it("sends a Device, an address and a mention to the API", () => {
    const p = logQuery({ ...emptyView, device: "02:00:5e:00:00:20", address: "192.168.88.20", mention: "198.51.100.7" })
    expect(p.get("device")).toBe("02:00:5e:00:00:20")
    expect(p.get("address")).toBe("192.168.88.20")
    expect(p.get("mention")).toBe("198.51.100.7")
    expect(isFiltered({ ...emptyView, mention: "198.51.100.7" })).toBe(true)
  })

  it("names the filters as the API does, repeating field", () => {
    const from = new Date("2026-12-08T10:00:00Z")
    const to = new Date("2026-12-08T11:00:00Z")
    const p = logQuery({ ...emptyView, severity: "error", unit: "a.service", regex: "^x", fields: ["k=v", "k2=v2"], group: "unit", session: "s" }, { from, to })
    expect(p.get("from")).toBe("2026-12-08T10:00:00.000Z")
    expect(p.get("to")).toBe("2026-12-08T11:00:00.000Z")
    expect(p.get("severity")).toBe("error")
    expect(p.get("unit")).toBe("a.service")
    expect(p.get("regex")).toBe("^x")
    expect(p.getAll("field")).toEqual(["k=v", "k2=v2"])
    expect(p.has("group")).toBe(false)
    expect(p.has("session")).toBe(false)
  })

  it("hides Flowmon's own lines when the view does, unless it picks that Data Source", () => {
    const hidden = { ...emptyView, own: false }
    expect(logQuery(hidden, undefined, true).getAll("excludeSource")).toEqual(["flowmon"])
    expect(logQuery(hidden).has("excludeSource")).toBe(false)
    expect(logQuery(emptyView, undefined, true).has("excludeSource")).toBe(false)
    expect(logQuery({ ...emptyView, own: true }, undefined, true).has("excludeSource")).toBe(false)
    expect(logQuery({ ...hidden, source: "flowmon" }, undefined, true).has("excludeSource")).toBe(false)
    expect(logQuery({ ...hidden, source: "ds-otlp" }, undefined, true).getAll("excludeSource")).toEqual(["flowmon"])
  })

  it("keeps the own-lines switch in the URL and out of what counts as a filter", () => {
    expect(parseLogView(new URLSearchParams("own=1")).own).toBe(true)
    expect(parseLogView(new URLSearchParams("own=0")).own).toBe(false)
    expect(isFiltered({ ...emptyView, own: true })).toBe(false)
    expect(withLogView(new URLSearchParams(), { ...emptyView, own: true }).get("own")).toBe("1")
    expect(withLogView(new URLSearchParams("own=1"), emptyView).has("own")).toBe(false)
  })

  it("has no time bounds without a window", () => {
    const p = logQuery(emptyView)
    expect(p.has("from")).toBe(false)
    expect(p.toString()).toBe("")
  })
})

describe("log API", () => {
  it("reads the Logs page and System logs from their own routes, with the same query", () => {
    const q = new URLSearchParams("severity=warning")
    expect(logTailURL(logsApi, q)).toBe("/api/logs/tail?severity=warning")
    expect(logTailURL(systemLogsApi, q)).toBe("/api/system-logs/tail?severity=warning")
  })
})

describe("download", () => {
  const line = (message: string): LogLine => ({ time: "2026-12-08T10:00:00Z", received: "2026-12-08T10:00:00Z", source: "flowmon", sender: "", host: "box", app: "collector", severity: 6, severityName: "info", message })

  it("writes one JSON object per line, so a bug report can attach it", () => {
    const out = toJSONL([line("a"), line('b "quoted"\nnext')])
    expect(out.endsWith("\n")).toBe(true)
    const rows = out.trimEnd().split("\n")
    expect(rows).toHaveLength(2)
    expect(JSON.parse(rows[1]).message).toBe('b "quoted"\nnext')
  })

  it("writes nothing for no lines", () => {
    expect(toJSONL([])).toBe("")
  })
})

describe("where a line has the text of a search anywhere", () => {
  const line: LogLine = {
    time: "2026-12-08T10:00:00Z",
    received: "2026-12-08T10:00:00Z",
    source: "ds",
    sender: "192.0.2.5",
    host: "mail",
    app: "stalwart",
    severity: 6,
    severityName: "info",
    message: "Authentication successful",
    fields: { accountName: "alice", details: "Authenticated with app password", listenerId: "imaps", __CURSOR: "s=993ab" },
    traceId: "ab12",
  }

  it("names the field, unless the message or what the row shows has it", () => {
    expect(matchOutsideMessage(line, "ALICE")).toEqual({ name: "accountName", value: "alice" })
    expect(matchOutsideMessage(line, "authentic")).toBeUndefined()
    expect(matchOutsideMessage(line, "stalwart")).toEqual({ name: "app", value: "stalwart" })
    expect(matchOutsideMessage(line, "stalwart", ["mail", "stalwart"])).toBeUndefined()
    expect(matchOutsideMessage(line, "192.0.2")).toEqual({ name: "sender", value: "192.0.2.5" })
    expect(matchOutsideMessage(line, "ab12")).toEqual({ name: "traceId", value: "ab12" })
  })

  it("says nothing without a search, and never names the journal's cursor", () => {
    expect(matchOutsideMessage(line, "")).toBeUndefined()
    expect(matchOutsideMessage(line, "993")).toBeUndefined()
  })

  it("cuts a long value to the part around the text", () => {
    const long = { ...line, fields: { path: `${"a".repeat(100)}needle${"b".repeat(100)}` } }
    expect(matchOutsideMessage(long, "needle")?.value).toBe(`…${"a".repeat(30)}needle${"b".repeat(30)}…`)
  })
})

describe("naming a Device on a line", () => {
  it("prefers the name given, then the vendor, then the MAC", () => {
    expect(deviceTitle({ mac: "02:00:5e:00:00:20", label: "Mail server", vendor: "Acme" })).toBe("Mail server")
    expect(deviceTitle({ mac: "02:00:5e:00:00:20", vendor: "Acme" })).toBe("Acme device")
    expect(deviceTitle({ mac: "02:00:5e:00:00:20" })).toBe("02:00:5e:00:00:20")
  })
})

describe("the histogram as chart points", () => {
  it("has a point per step, at its start and middle, with every severity counted and 0 for none", () => {
    const points = histogramPoints({
      from: "2026-12-08T10:00:00Z",
      to: "2026-12-08T10:02:00Z",
      step: 60,
      series: [{ severity: "error", counts: [1, 0] }, { severity: "info", counts: [3, 4] }],
      cutShort: [],
    })
    const at = Date.parse("2026-12-08T10:00:00Z")
    expect(points.map((p) => [p.time - at, p.mid - at, p.error, p.info, p.debug])).toEqual([
      [0, 30_000, 1, 3, 0],
      [60_000, 90_000, 0, 4, 0],
    ])
    expect(histogramPoints({ from: "2026-12-08T10:00:00Z", to: "2026-12-08T10:02:00Z", step: 60, series: [], cutShort: [] })).toEqual([])
  })
})
