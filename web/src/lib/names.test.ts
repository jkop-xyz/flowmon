import { describe, expect, it, vi } from "vitest"

import type { DataSource, SourceKind } from "@/lib/api"
import { batcher } from "@/lib/batcher"
import { bestName, sourceName } from "@/lib/names"

describe("bestName", () => {
  const found = { status: "resolved" as const, device: { mac: "02:00:5e:00:00:20", label: "Old name", vendor: "Acme" } }

  it("takes a Device's name from the labels once they have loaded, so a cleared name is gone", () => {
    expect(bestName(found, {}).name).toBe("Acme device")
    expect(bestName(found, { "02:00:5e:00:00:20": "New name" }).name).toBe("New name")
  })

  it("uses the server's name for the Device only while the labels load", () => {
    expect(bestName(found, undefined).name).toBe("Old name")
  })
})

describe("sourceName", () => {
  const kinds = [{ name: "syslog", title: "Syslog" }] as SourceKind[]
  const sources = [{ id: "aaaaaaaaaaaaaaaa", kind: "syslog", name: "Network devices" }] as DataSource[]
  const data = { kinds, sources }

  it("calls one the loaded list lacks a deleted source, never by its ID", () => {
    expect(sourceName("bbbbbbbbbbbbbbbb", data).text).toBe("deleted source")
    expect(sourceName("aaaaaaaaaaaaaaaa", data).text).toBe("Network devices (Syslog)")
    expect(sourceName("flowmon", data).text).toBe("Flowmon (internal)")
  })

  it("numbers deleted sources that appear together", () => {
    const among = ["bbbbbbbbbbbbbbbb", "aaaaaaaaaaaaaaaa", "cccccccccccccccc", "flowmon"]
    expect(sourceName("bbbbbbbbbbbbbbbb", data, among).text).toBe("deleted source 1")
    expect(sourceName("cccccccccccccccc", data, among).text).toBe("deleted source 2")
  })

  it("doesn't call a source deleted when the list failed to load", () => {
    expect(sourceName("bbbbbbbbbbbbbbbb").text).toBe("unknown source")
  })
})

describe("batcher", () => {
  it("splits a batch over the cap into several requests", async () => {
    vi.useFakeTimers()
    const fetchMany = vi.fn((keys: string[]) => Promise.resolve(Object.fromEntries(keys.map((k) => [k, k.toUpperCase()]))))
    const load = batcher(fetchMany, "none", 200)
    const keys = Array.from({ length: 450 }, (_, i) => `k${i}`)
    const answers = Promise.all(keys.map(load))
    await vi.advanceTimersByTimeAsync(20)
    expect(fetchMany.mock.calls.map(([k]) => k.length)).toEqual([200, 200, 50])
    expect(await answers).toEqual(keys.map((k) => k.toUpperCase()))
    vi.useRealTimers()
  })

  it("resolves a failed request, and a key the answer lacks, to no name", async () => {
    vi.useFakeTimers()
    const failing = batcher(() => Promise.reject(new Error("down")), "none")
    const missing = batcher(() => Promise.resolve({ a: "A" } as Record<string, string>), "none")
    const answers = Promise.all([failing("a"), failing("b"), missing("a"), missing("b")])
    await vi.advanceTimersByTimeAsync(20)
    expect(await answers).toEqual(["none", "none", "A", "none"])
    vi.useRealTimers()
  })
})
