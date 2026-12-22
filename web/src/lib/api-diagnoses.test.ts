import { afterEach, describe, expect, it, vi } from "vitest"

import { fetchChannels, fetchSources, fetchStorage, sharedChannels, testStorage } from "@/lib/api"

/** Answers every request with body, as the server would. */
function answer(body: unknown) {
  vi.stubGlobal(
    "fetch",
    vi.fn(
      async () => new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }),
    ),
  )
}

afterEach(() => vi.unstubAllGlobals())

describe("errors parsed at the API boundary", () => {
  it("keeps a Source's error only as the raw text of its diagnosis", async () => {
    answer({ kinds: [], sources: [{ id: "s1", health: { state: "failing", error: "dial udp: refused" } }] })
    const { sources } = await fetchSources()
    expect(sources[0].health).toEqual({ state: "failing", diagnosis: { code: "unknown", raw: "dial udp: refused" } })
  })

  it("keeps the server's diagnosis of a Source", async () => {
    const diagnosis = { code: "port_in_use", params: { port: "514" }, raw: "bind: in use" }
    answer({ kinds: [], sources: [{ id: "s1", health: { state: "failing", error: "bind: in use", diagnosis } }] })
    expect((await fetchSources()).sources[0].health).toEqual({ state: "failing", diagnosis })
  })

  it("turns a Channel's problem and failed test into diagnoses", async () => {
    answer([{ id: "c1", problem: "secrets can't be read", lastTest: { at: "t", ok: false, message: "403" } }])
    const [c] = await fetchChannels()
    expect(c.problem).toEqual({ code: "unknown", raw: "secrets can't be read" })
    expect(c.lastTest).toEqual({ at: "t", ok: false, diagnosis: { code: "unknown", raw: "403" } })
  })

  it("keeps what a passed test found", async () => {
    answer({ ok: true, message: "Connected" })
    expect(await sharedChannels.test("c1")).toEqual({ ok: true, message: "Connected" })
  })

  it("turns a storage connection's problem and a move's wait into diagnoses", async () => {
    answer({
      engines: [],
      connections: [{ id: "ch", problem: "connection refused" }],
      stores: [{ store: "flows", waiting: "ClickHouse is down" }],
    })
    const s = await fetchStorage()
    expect(s.connections[0].problem).toEqual({ code: "unknown", raw: "connection refused" })
    expect(s.stores[0].waiting).toEqual({ code: "unknown", raw: "ClickHouse is down" })
  })

  it("keeps a storage test's own words as the cause of its failure, under its outcome's headline", async () => {
    answer({ outcome: "wrong-login", message: "ClickHouse refused the login." })
    expect(await testStorage({ engine: "clickhouse", values: {} })).toEqual({
      ok: false,
      diagnosis: { code: "unknown", raw: "ClickHouse refused the login." },
      cause: "ClickHouse refused the login.",
      headline: "The server refused the login",
    })
  })
})
