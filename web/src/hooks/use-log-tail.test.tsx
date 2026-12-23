// @vitest-environment jsdom
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query"
import { act, cleanup, renderHook } from "@testing-library/react"
import type { ReactNode } from "react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { useLogTail } from "@/hooks/use-log-tail"
import { logsApi } from "@/lib/logs"
import { roots } from "@/lib/queries"
import { createQueryClient } from "@/lib/query-client"

/** An EventSource the test answers for. */
class FakeSource extends EventTarget {
  static CLOSED = 2
  static all: FakeSource[] = []
  readyState = 0
  onopen?: () => void
  onerror?: () => void
  url: string
  constructor(url: string) {
    super()
    this.url = url
    FakeSource.all.push(this)
  }
  close() {
    this.readyState = 2
  }
  opened() {
    this.readyState = 1
    this.onopen?.()
  }
  /** The stream ended: the browser reconnects by itself. */
  dropped() {
    this.readyState = 0
    this.onerror?.()
  }
  /** The answer was an error: the browser gives up. */
  failed() {
    this.readyState = 2
    this.onerror?.()
  }
  lines(id: string, ...messages: string[]) {
    this.dispatchEvent(new MessageEvent("lines", { data: JSON.stringify(messages.map((message) => ({ message }))), lastEventId: id }))
  }
  position(id: string) {
    this.dispatchEvent(new MessageEvent("position", { data: "{}", lastEventId: id }))
  }
}

let client: QueryClient
/** What the server answers when it is asked whether the stream may be opened. */
let answer: () => Response
let asked: string[]

beforeEach(() => {
  vi.useFakeTimers()
  FakeSource.all = []
  asked = []
  answer = () => new Response("")
  vi.stubGlobal("EventSource", FakeSource)
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      asked.push(url)
      return answer()
    }),
  )
  client = createQueryClient()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const source = () => FakeSource.all.at(-1)!
const wait = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const refuse = (status: number, error: string) => () => new Response(JSON.stringify({ error }), { status })

function tail(query = "q=smtp") {
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
  const hook = renderHook(({ q }) => useLogTail(logsApi, q), { wrapper, initialProps: { q: query } })
  act(() => hook.result.current.dispatch({ type: "start" }))
  return hook
}

describe("useLogTail", () => {
  it("opens a stream that was closed for good again, from the last line it sent", async () => {
    const { result } = tail()
    act(() => {
      source().opened()
      source().lines("7", "one")
      source().failed()
    })
    expect(result.current.stream.state).toBe("dropped")
    await wait(1000)
    expect(FakeSource.all).toHaveLength(2)
    expect(new URL(source().url, "http://x").searchParams.get("after")).toBe("7")
    act(() => {
      source().opened()
      source().lines("8", "two")
    })
    expect(result.current.stream.state).toBe("open")
    expect(result.current.tail).toMatchObject({ mode: "live", lines: [{ message: "two" }, { message: "one" }] })
  })

  it("opens a stream again from where it was, also when no line matched since", async () => {
    const { result } = tail()
    const after = () => new URL(source().url, "http://x").searchParams.get("after")
    act(() => {
      source().opened()
      source().position("5")
      source().failed()
    })
    await wait(1000)
    expect(after()).toBe("5")
    act(() => {
      source().opened()
      source().lines("7", "one")
      source().position("9")
      source().failed()
    })
    await wait(1000)
    expect(FakeSource.all).toHaveLength(3)
    expect(after()).toBe("9")
    expect(result.current.tail).toMatchObject({ mode: "live", lines: [{ message: "one" }] })
  })

  it("leaves a stream that only ended to the browser", async () => {
    const { result } = tail()
    act(() => {
      source().opened()
      source().dropped()
    })
    expect(result.current.stream.state).toBe("dropped")
    await wait(600_000)
    expect(FakeSource.all).toHaveLength(1)
    expect(asked).toHaveLength(0)
  })

  it("waits longer after each try, up to a minute, and starts over once it was open", async () => {
    answer = refuse(502, "bad gateway")
    tail()
    act(() => source().failed())
    const at: number[] = []
    for (let s = 1; s <= 200; s++) {
      const before = asked.length
      await wait(1000)
      if (asked.length > before) at.push(s)
    }
    expect(at).toEqual([1, 3, 7, 15, 31, 63, 123, 183])
    expect(FakeSource.all).toHaveLength(1)
    answer = () => new Response("")
    await wait(60_000)
    expect(FakeSource.all).toHaveLength(2)
    act(() => {
      source().opened()
      source().failed()
    })
    await wait(1000)
    expect(FakeSource.all).toHaveLength(3)
  })

  it.each([
    [401, "unauthenticated", "you are signed out", true],
    [403, "forbidden", "you may no longer read these logs", true],
    [400, "regex: missing closing )", "regex: missing closing )", false],
  ])("stops for good on %i and says why", async (status, error, why, session) => {
    const invalidate = vi.spyOn(client, "invalidateQueries")
    answer = refuse(status, error)
    const { result } = tail()
    act(() => source().failed())
    await wait(1000)
    expect(result.current.stream).toEqual({ state: "refused", why })
    await wait(3_600_000)
    expect(asked).toHaveLength(1)
    expect(FakeSource.all).toHaveLength(1)
    expect(invalidate.mock.calls.some(([f]) => f?.queryKey === roots.session)).toBe(session)
    // Turning Live tail off and on tries again.
    answer = () => new Response("")
    act(() => result.current.dispatch({ type: "stop" }))
    act(() => result.current.dispatch({ type: "start" }))
    expect(FakeSource.all).toHaveLength(2)
    expect(result.current.stream.state).toBe("open")
  })

  it("stops trying when it is turned off, the query changes or the page is left", async () => {
    const { result, rerender, unmount } = tail()
    act(() => source().failed())
    act(() => result.current.dispatch({ type: "stop" }))
    await wait(600_000)
    expect(FakeSource.all).toHaveLength(1)
    act(() => result.current.dispatch({ type: "start" }))
    act(() => source().failed())
    rerender({ q: "q=imap" })
    await wait(600_000)
    expect(FakeSource.all.map((s) => s.url)).toEqual(["/api/logs/tail?q=smtp", "/api/logs/tail?q=smtp", "/api/logs/tail?q=imap"])
    act(() => source().failed())
    unmount()
    await wait(600_000)
    expect(FakeSource.all).toHaveLength(3)
    expect(asked).toHaveLength(0)
  })
})
