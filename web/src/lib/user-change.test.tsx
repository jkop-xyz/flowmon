// @vitest-environment jsdom
import { QueryClientProvider, useQueryClient } from "@tanstack/react-query"
import { act, cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { AuthGate } from "@/components/auth-gate"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { Toaster } from "@/components/toaster"
import { getJSON, postJSON } from "@/lib/api"
import { profileQuery } from "@/lib/queries"
import { createQueryClient, useSaveMutation } from "@/lib/query-client"
import { toast } from "@/lib/toast"
import { ProfilePage } from "@/pages/profile-page"

/** Who the browser's cookie signs in; null once that session ended. */
let who: string | null
let calls: string[]
/** The answer to /api/late, given when the test says so. */
let answerLate: (body: unknown) => void

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

function answer(path: string, method: string): Response | Promise<Response> {
  calls.push(`${method} ${path}`)
  if (path === "/api/setup/status") return json({ step: "done" })
  if (path === "/api/auth/methods") return json({ sso: { enabled: false } })
  if (path === "/api/auth/login") {
    who = "ben"
    return json({ user: { username: "ben" } })
  }
  if (!who) return json({ error: "unauthenticated" }, 401)
  if (path === "/api/auth/session") return json({ user: { username: who, role: "operator", permissions: ["read"] } })
  if (path === "/api/me") {
    return json({ profile: { username: who, role: "operator", email: `${who}@example.org`, hasPassword: true, created: "2026-12-01T10:00:00Z" } })
  }
  if (path === "/api/late") return new Promise((resolve) => (answerLate = (body) => resolve(json(body))))
  return json({ error: "not in this test" }, 500)
}

beforeEach(() => {
  who = "ann"
  calls = []
  vi.useFakeTimers({ shouldAdvanceTime: true })
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => answer(String(input), init?.method ?? "GET")))
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  toast.clear()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const advance = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms))
const user = () => userEvent.setup({ advanceTimers: vi.advanceTimersByTime })

/** Saves that put their answer in the cache: after the save, inside it, and one waiting for another. */
function Saves() {
  const client = useQueryClient()
  const keep = (v: unknown) => void client.setQueryData(["kept"], v)
  const after = useSaveMutation({ mutationFn: () => postJSON("/api/late", {}), onSuccess: keep }, { success: "Saved it." })
  const inside = useSaveMutation({ mutationFn: () => postJSON("/api/late", {}).then(keep) }, { success: "Saved it." })
  const queued = useSaveMutation({
    mutationFn: (path: string) => postJSON(path, {}),
    scope: { id: "one-by-one" },
  }, { success: "Saved it." })
  return (
    <>
      <button onClick={() => after.mutate()}>Save after</button>
      <button onClick={() => inside.mutate()}>Save inside</button>
      <button onClick={() => { queued.mutate("/api/late"); queued.mutate("/api/second") }}>Save two</button>
    </>
  )
}

async function open() {
  const client = createQueryClient()
  render(
    <QueryClientProvider client={client}>
      <AuthGate>
        <MemoryRouter initialEntries={["/profile#account"]}>
          <ConfirmProvider><ProfilePage /></ConfirmProvider>
          <Toaster />
        </MemoryRouter>
        <Saves />
      </AuthGate>
    </QueryClientProvider>,
  )
  await advance(50)
  return client
}

const email = () => (screen.getByLabelText("Email address") as HTMLInputElement).value
/** What the cache still holds data of, by the first part of its key. */
const cached = (client: ReturnType<typeof createQueryClient>) =>
  client.getQueryCache().getAll().filter((q) => q.state.data !== undefined).map((q) => String(q.queryKey[0]))

describe("when the session ends by itself", () => {
  it.each([
    ["the minute's check finds it", () => advance(61_000)],
    ["another request is refused", null],
  ])("keeps nothing that was read: %s", async (_name, wait) => {
    const client = await open()
    client.setQueryData(["read-before"], "ann's")
    expect(cached(client)).toContain("read-before")
    who = null
    if (wait) await wait()
    else await act(() => client.refetchQueries({ queryKey: profileQuery().queryKey }))
    await advance(50)
    expect(screen.getByRole("button", { name: "Log in" })).toBeTruthy()
    expect(cached(client).filter((k) => !["session", "setup", "sign-in-methods"].includes(k))).toEqual([])
  })

  it("shows the next user their own data and form, never the last one's", async () => {
    const client = await open()
    expect(email()).toBe("ann@example.org")
    await user().type(screen.getByLabelText("Email address"), "x")
    who = null
    await act(() => client.refetchQueries({ queryKey: ["session"] }))
    await advance(50)
    await user().type(screen.getByLabelText("Username"), "ben")
    await user().type(screen.getByLabelText("Password"), "example-password")
    const seen: string[] = []
    const watch = new MutationObserver(() => {
      const el = document.querySelector<HTMLInputElement>("#profile-email")
      if (el) seen.push(el.value)
    })
    watch.observe(document.body, { childList: true, subtree: true })
    await user().click(screen.getByRole("button", { name: "Log in" }))
    await advance(2000)
    watch.disconnect()
    expect(email()).toBe("ben@example.org")
    expect(new Set(seen)).toEqual(new Set(["ben@example.org"]))
  })
})

describe("when another user signs in on another tab", () => {
  const swap = async (client: ReturnType<typeof createQueryClient>) => {
    who = "ben"
    await act(() => client.refetchQueries({ queryKey: ["session"] }))
    await advance(50)
  }

  it("starts the app afresh for them", async () => {
    const client = await open()
    client.setQueryData(["read-before"], "ann's")
    await user().type(screen.getByLabelText("Email address"), "x")
    await swap(client)
    expect(email()).toBe("ben@example.org")
    expect(client.getQueryData(["read-before"])).toBeUndefined()
  })

  it("fills the form with their address even before the session check", async () => {
    const client = await open()
    who = "ben"
    await act(() => client.refetchQueries({ queryKey: profileQuery().queryKey }))
    await advance(50)
    expect(email()).toBe("ben@example.org")
  })

  it.each(["Save after", "Save inside"])("drops the answer to a save under way: %s", async (name) => {
    const client = await open()
    await user().click(screen.getByRole("button", { name }))
    await swap(client)
    answerLate("ann's")
    await advance(50)
    expect(client.getQueryData(["kept"])).toBeUndefined()
    expect(screen.queryByText("Saved it.")).toBeNull()
  })

  it("drops the answer to a read under way", async () => {
    const client = await open()
    const read = getJSON("/api/late").then((v) => client.setQueryData(["kept"], v)).catch(() => {})
    await swap(client)
    answerLate("ann's")
    await act(() => read)
    expect(client.getQueryData(["kept"])).toBeUndefined()
  })

  it("doesn't send a save that was waiting for the one before", async () => {
    const client = await open()
    await user().click(screen.getByRole("button", { name: "Save two" }))
    await swap(client)
    answerLate({})
    await advance(50)
    expect(calls).toContain("POST /api/late")
    expect(calls).not.toContain("POST /api/second")
  })

  it("takes away the last user's messages, whose Undo would act for the next one", async () => {
    const client = await open()
    act(() => toast.success("Rule deleted.", { undo: async () => {} }))
    expect(screen.getByRole("button", { name: "Undo" })).toBeTruthy()
    await swap(client)
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull()
  })
})
