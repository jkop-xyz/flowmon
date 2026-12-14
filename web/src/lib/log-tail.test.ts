import { describe, expect, it } from "vitest"

import { pendingCount, tailOff, tailReducer, type Tail, type TailEvent } from "@/lib/log-tail"
import type { LogLine } from "@/lib/logs"

const line = (n: number): LogLine => ({
  time: `2026-12-08T10:00:0${n}Z`,
  received: `2026-12-08T10:00:0${n}Z`,
  source: "ds",
  sender: "192.0.2.1",
  host: "h",
  app: "a",
  severity: 6,
  severityName: "info",
  message: `line ${n}`,
})

const run = (events: TailEvent[], from: Tail = tailOff) => events.reduce(tailReducer, from)
const messages = (t: Tail) => (t.mode === "off" ? [] : t.lines.map((l) => l.message))

describe("live tail", () => {
  it("starts empty and puts each batch on top, newest first", () => {
    const t = run([{ type: "start" }, { type: "lines", lines: [line(1), line(2)] }, { type: "lines", lines: [line(3)] }])
    expect(t.mode).toBe("live")
    expect(messages(t)).toEqual(["line 3", "line 2", "line 1"])
  })

  it("ignores lines while off", () => {
    expect(run([{ type: "lines", lines: [line(1)] }])).toEqual(tailOff)
  })

  it("holds new lines back while paused and shows them on resume", () => {
    const paused = run([{ type: "start" }, { type: "lines", lines: [line(1)] }, { type: "pause" }, { type: "lines", lines: [line(2), line(3)] }])
    expect(paused.mode).toBe("paused")
    expect(messages(paused)).toEqual(["line 1"])
    expect(pendingCount(paused)).toBe(2)
    const resumed = tailReducer(paused, { type: "resume" })
    expect(resumed.mode).toBe("live")
    expect(messages(resumed)).toEqual(["line 3", "line 2", "line 1"])
    expect(pendingCount(resumed)).toBe(0)
  })

  it("can only pause when live and resume when paused", () => {
    expect(run([{ type: "pause" }])).toEqual(tailOff)
    expect(run([{ type: "resume" }])).toEqual(tailOff)
    const live = run([{ type: "start" }])
    expect(tailReducer(live, { type: "resume" })).toBe(live)
    expect(tailReducer(tailReducer(live, { type: "pause" }), { type: "pause" }).mode).toBe("paused")
  })

  it("clears the lines when the filters change, and goes live even from paused", () => {
    const t = run([{ type: "start" }, { type: "lines", lines: [line(1)] }, { type: "pause" }, { type: "restart" }])
    expect(t).toEqual({ mode: "live", lines: [] })
    expect(run([{ type: "restart" }])).toEqual(tailOff)
  })

  it("stops from any state", () => {
    expect(run([{ type: "start" }, { type: "pause" }, { type: "stop" }])).toEqual(tailOff)
  })

  it("keeps only the newest lines", () => {
    const many = Array.from({ length: 1200 }, (_, i) => ({ ...line(1), message: `m${i}` }))
    const t = run([{ type: "start" }, { type: "lines", lines: many }])
    expect(messages(t)).toHaveLength(1000)
    expect(messages(t)[0]).toBe("m1199")
  })
})
