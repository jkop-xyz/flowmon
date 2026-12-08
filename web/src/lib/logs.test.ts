import { describe, expect, it } from "vitest"

import { emptyView, isFiltered, logQuery, parseLogView, withLogView, type LogView } from "@/lib/logs"

describe("log view in the URL", () => {
  const view: LogView = {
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
    group: "unit",
    session: "ab12",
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

  it("has no time bounds without a window", () => {
    const p = logQuery(emptyView)
    expect(p.has("from")).toBe(false)
    expect(p.toString()).toBe("")
  })
})
