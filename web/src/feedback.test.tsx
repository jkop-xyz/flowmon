// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { useState, type ReactNode } from "react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ChangePasswordForm } from "@/components/change-password-form"
import { CollapsibleRow } from "@/components/collapsible-row"
import { ExporterActions, ApproveStep } from "@/components/exporter-approval"
import { RulesTab } from "@/components/notification-rules"
import { ClassificationHistory } from "@/components/classification-history"
import { LearningPeriodRow } from "@/components/collection-settings"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { GuardedSheet } from "@/components/guarded-sheet"
import { Toaster } from "@/components/toaster"
import { SheetContent, SheetTitle } from "@/components/ui/sheet"
import { useDraft } from "@/hooks/use-draft"
import { createQueryClient, useSaveMutation } from "@/lib/query-client"
import type { ExporterStatus, NotificationRule } from "@/lib/api"
import { toast } from "@/lib/toast"

const fetchMock = vi.fn()
beforeEach(() => {
  fetchMock.mockReset()
  vi.stubGlobal("fetch", fetchMock)
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  Element.prototype.scrollIntoView = () => {}
})
afterEach(() => {
  cleanup()
  toast.clear()
  vi.unstubAllGlobals()
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

function renderApp(ui: ReactNode) {
  return render(
    <QueryClientProvider client={createQueryClient()}>
      <MemoryRouter>
        <ConfirmProvider>
          {ui}
          <Toaster />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function Rename({ fail, undo }: { fail?: boolean; undo?: () => Promise<unknown> }) {
  const rename = useSaveMutation(
    {
      mutationFn: async () => {
        if (fail) throw new Error("the disk is full")
      },
    },
    { success: "Name saved.", undo, failed: "Couldn't save the name", show: "name-field" },
  )
  return (
    <>
      <input id="name-field" aria-label="Name" />
      <button onClick={() => rename.mutate()}>Save</button>
    </>
  )
}

describe("a save", () => {
  it("says so in a polite status, and Undo puts it back", async () => {
    const undo = vi.fn().mockResolvedValue(undefined)
    renderApp(<Rename undo={undo} />)
    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    expect((await screen.findByText("Name saved.")).closest("[role=status]")).toBeTruthy()
    await userEvent.click(screen.getByRole("button", { name: "Undo" }))
    expect(undo).toHaveBeenCalledOnce()
    expect(await screen.findByText("Undone.")).toBeTruthy()
  })

  it("says what failed, and Show moves focus to the control without the toast taking it", async () => {
    renderApp(<Rename fail />)
    await userEvent.click(screen.getByRole("button", { name: "Save" }))
    const message = await screen.findByText("Couldn't save the name: the disk is full")
    expect(message.closest("[role=alert]")).toBeTruthy()
    expect(document.activeElement).not.toBe(screen.getByRole("button", { name: "Show" }))
    await userEvent.click(screen.getByRole("button", { name: "Show" }))
    expect(document.activeElement).toBe(screen.getByLabelText("Name"))
  })
})

describe("a destructive action", () => {
  const history = { changes: [{ t: "2026-12-01T10:00:00Z", description: "Edge router by address" }] }

  it("asks first, names what is lost, and removes only after the button", async () => {
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) =>
      init?.method === "DELETE" ? json({ ok: true }) : json(history),
    )
    renderApp(<ClassificationHistory address="198.51.100.1" />)
    await userEvent.click(await screen.findByRole("button", { name: /Remove the change at/ }))
    expect(await screen.findByRole("alertdialog")).toBeTruthy()
    expect(within(screen.getByRole("alertdialog")).getByText(/Flows keep the classification they got/)).toBeTruthy()
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "DELETE")).toBe(false)
    await userEvent.click(screen.getByRole("button", { name: "Remove change" }))
    expect(await screen.findByText("Classification change removed.")).toBeTruthy()
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === "DELETE")).toBe(true)
  })

  it("does nothing on Cancel", async () => {
    fetchMock.mockImplementation(async () => json(history))
    renderApp(<ClassificationHistory address="198.51.100.1" />)
    await userEvent.click(await screen.findByRole("button", { name: /Remove the change at/ }))
    await userEvent.click(await screen.findByRole("button", { name: "Cancel" }))
    expect(fetchMock.mock.calls.every(([, init]) => init?.method !== "DELETE")).toBe(true)
  })
})

function Draft({ onClose }: { onClose: () => void }) {
  return (
    <GuardedSheet thing="Channel" onClose={onClose}>
      <SheetContent>
        <SheetTitle>Channel</SheetTitle>
        <DraftForm />
      </SheetContent>
    </GuardedSheet>
  )
}
function DraftForm() {
  const [name, setName] = useState("")
  useDraft({ name })
  return <input aria-label="Channel name" value={name} onChange={(e) => setName(e.target.value)} />
}

describe("a sheet with unsaved changes", () => {
  it("closes at once when nothing changed", async () => {
    const onClose = vi.fn()
    renderApp(<Draft onClose={onClose} />)
    await userEvent.keyboard("{Escape}")
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(screen.queryByRole("alertdialog")).toBeNull()
  })

  it("asks before it throws a draft away, and keeps it on Cancel", async () => {
    const onClose = vi.fn()
    renderApp(<Draft onClose={onClose} />)
    await userEvent.type(screen.getByLabelText("Channel name"), "ntfy")
    await userEvent.keyboard("{Escape}")
    expect(await screen.findByText("Discard this Channel?")).toBeTruthy()
    await userEvent.click(screen.getByRole("button", { name: "Keep editing" }))
    expect(onClose).not.toHaveBeenCalled()
    await userEvent.keyboard("{Escape}")
    await userEvent.click(await screen.findByRole("button", { name: "Discard" }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
  })
})

describe("a field error", () => {
  it("shows under the field in Flowmon's words, marks the input, and sends nothing", async () => {
    renderApp(<ChangePasswordForm />)
    await userEvent.click(screen.getByRole("button", { name: "Change password" }))
    const input = screen.getByLabelText("Current password")
    expect(await screen.findByText("Enter your current password.")).toBeTruthy()
    expect(input.getAttribute("aria-invalid")).toBe("true")
    expect(input.getAttribute("aria-describedby")).toBe("current-password-error")
    expect(document.activeElement).toBe(input)
    expect(fetchMock).not.toHaveBeenCalled()
  })
})

describe("an auto-saved field", () => {
  const admin = { user: { username: "me", role: "admin", permissions: ["read", "settings:write"] } }

  it("goes back to the saved value on failure and says so", async () => {
    const settings = { learningDays: 7 }
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) =>
      url === "/api/auth/session"
        ? json(admin)
        : init?.method === "PUT"
          ? json({ error: "the store is read-only" }, 500)
          : json(settings),
    )
    renderApp(<LearningPeriodRow />)
    await userEvent.click(await screen.findByRole("button", { name: "Learning period" }))
    const input = await screen.findByLabelText("Days")
    await userEvent.clear(input)
    await userEvent.type(input, "30")
    await userEvent.tab()
    expect((await screen.findAllByText(/the store is read-only/)).length).toBe(2) // on the card and in the toast
    expect(screen.getByRole("button", { name: "Show" })).toBeTruthy()
    await waitFor(() => expect((input as HTMLInputElement).value).toBe("7"))
  })

  it("saves on leaving the field and says Saved", async () => {
    let learningDays = 7
    fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === "/api/auth/session") return json(admin)
      if (init?.method === "PUT") learningDays = JSON.parse(init.body as string).learningDays
      return json({ learningDays })
    })
    renderApp(<LearningPeriodRow />)
    await userEvent.click(await screen.findByRole("button", { name: "Learning period" }))
    const input = await screen.findByLabelText("Days")
    await userEvent.clear(input)
    await userEvent.type(input, "30")
    await userEvent.tab()
    // The card says Saved itself; the toast stays quiet, so it is said once.
    expect(await screen.findByText("Saved")).toBeTruthy()
    expect(screen.queryByText("Learning period saved.")).toBeNull()
  })
})

describe("Undo", () => {
  const pending = { address: "198.51.100.9", approval: "pending", name: "", role: "edge", classificationMode: "address", templates: [], pendingDroppedRecords: 0 } as unknown as ExporterStatus

  it("puts a pending Exporter back to pending by forgetting it, not by receiving it, which approves", async () => {
    fetchMock.mockImplementation(async () => json({}))
    renderApp(<ApproveStep exporter={pending} />)
    await userEvent.click(screen.getByRole("button", { name: "Ignore" }))
    await userEvent.click(await screen.findByRole("button", { name: "Ignore 198.51.100.9" }))
    await userEvent.click(await screen.findByRole("button", { name: "Undo" }))
    expect(await screen.findByText("Undone.")).toBeTruthy()
    const calls = fetchMock.mock.calls.map(([url, init]) => `${init?.method ?? "GET"} ${url}`)
    expect(calls).toContain("DELETE /api/exporters/198.51.100.9")
    expect(calls.some((c) => c.endsWith("/receive"))).toBe(false)
  })

  it("puts an approved Exporter back by receiving it again", async () => {
    fetchMock.mockImplementation(async (url: string) =>
      json(url === "/api/auth/session" ? { user: { username: "me", role: "admin", permissions: ["read", "exporters:write"] } } : {}),
    )
    renderApp(<ExporterActions exporter={{ ...pending, approval: "approved" }} />)
    await userEvent.click(await screen.findByRole("button", { name: "Exporter actions" }))
    await userEvent.click(await screen.findByRole("menuitem", { name: "Ignore this Exporter" }))
    await userEvent.click(await screen.findByRole("button", { name: "Ignore 198.51.100.9" }))
    await userEvent.click(await screen.findByRole("button", { name: "Undo" }))
    await screen.findByText("Undone.")
    expect(fetchMock.mock.calls.some(([url, init]) => init?.method === "POST" && String(url).endsWith("/receive"))).toBe(true)
  })
})

/** A server for the Rules tab that keeps what it is told, answers a PUT after `delay`, and fails a PUT while `failing`. */
function rulesServer(delay = 0) {
  const channel = (id: string) => ({ id, kind: "ntfy", kindName: "ntfy", name: id, enabled: true, settings: {}, secretsSet: [], created: "", updated: "" })
  const state = {
    rule: { id: "r1", template: "t", name: "Traffic spike", sentence: "When traffic spikes", kinds: [], builtin: true, enabled: true, recipients: [] as string[], cooldownSeconds: 0, batches: false, params: [], lastFired: null } as NotificationRule,
    puts: [] as unknown[],
    failing: false,
  }
  fetchMock.mockImplementation(async (url: string, init?: RequestInit) => {
    if (init?.method === "PUT") {
      const update = JSON.parse(init.body as string)
      state.puts.push(update)
      await new Promise((r) => setTimeout(r, delay))
      if (state.failing) return json({ error: "the disk is full" }, 500)
      state.rule = { ...state.rule, ...update }
      return json(state.rule)
    }
    if (url === "/api/auth/session") return json({ user: { username: "me", role: "operator", permissions: ["read", "rules:write"] } })
    if (url === "/api/notifications/rules") return json([state.rule])
    if (url === "/api/notifications/channels") return json([channel("alpha"), channel("beta")])
    if (url === "/api/me/notifications") return json({ id: "u1", username: "me", email: { address: "", use: false, available: false }, mutedRules: [], channels: [], kinds: [] })
    return json([])
  })
  return state
}

describe("a Rule's chips", () => {
  it("keep both of two quick clicks while the first save is still running", async () => {
    const server = rulesServer(60)
    renderApp(<RulesTab />)
    const alpha = await screen.findByRole("button", { name: "alpha" })
    const beta = screen.getByRole("button", { name: "beta" })
    await userEvent.click(alpha)
    await userEvent.click(beta)
    await waitFor(() => expect(server.puts.length).toBe(2))
    await waitFor(() => expect(server.rule.recipients).toEqual(["alpha", "beta"]))
  })

  it("Undo on an older toast takes back only its own change", async () => {
    const server = rulesServer()
    renderApp(<RulesTab />)
    await userEvent.click(await screen.findByRole("switch", { name: "Traffic spike is on" }))
    await screen.findByText("Traffic spike is off.")
    await userEvent.click(screen.getByRole("button", { name: "beta" }))
    await screen.findByText("Who Traffic spike tells is saved.")
    await userEvent.click(within(screen.getByText("Traffic spike is off.").parentElement!).getByRole("button", { name: "Undo" }))
    await screen.findByText("Undone.")
    expect(server.rule.enabled).toBe(true)
    expect(server.rule.recipients).toEqual(["beta"])
  })

  it("announce a failed save once, by the toast", async () => {
    const server = rulesServer()
    server.failing = true
    renderApp(<RulesTab />)
    await userEvent.click(await screen.findByRole("button", { name: "alpha" }))
    await screen.findByText(/Couldn't save the Rule: the disk is full/)
    expect(screen.getAllByRole("alert").filter((a) => a.textContent?.includes("the disk is full")).length).toBe(1)
    expect(screen.getByText(/Didn't save: the disk is full/)).toBeTruthy()
  })
})

describe("a toast", () => {
  it("is one toast when the same words come twice", () => {
    renderApp(null)
    act(() => {
      toast.success("Saved it.")
      toast.success("Saved it.")
    })
    expect(screen.getAllByText("Saved it.").length).toBe(1)
  })

  it("waits while the pointer is on it and goes after it leaves", () => {
    vi.useFakeTimers()
    try {
      renderApp(null)
      act(() => toast.success("Saved it."))
      const item = screen.getByText("Saved it.").parentElement!
      fireEvent.pointerEnter(item)
      act(() => void vi.advanceTimersByTime(60_000))
      expect(screen.queryByText("Saved it.")).not.toBeNull()
      fireEvent.pointerLeave(item)
      act(() => void vi.advanceTimersByTime(6_000))
      expect(screen.queryByText("Saved it.")).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it("does not count as a click outside the sheet that is open", async () => {
    const onClose = vi.fn()
    renderApp(<Draft onClose={onClose} />)
    await userEvent.type(screen.getByLabelText("Channel name"), "ntfy")
    const undo = vi.fn().mockResolvedValue(undefined)
    act(() => toast.success("Saved something else.", { undo }))
    await userEvent.setup({ pointerEventsCheck: 0 }).click(await screen.findByRole("button", { name: "Undo" }))
    expect(undo).toHaveBeenCalledOnce()
    expect(screen.queryByRole("alertdialog")).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
  })

  it("Show opens the closed row around the control before it focuses it", async () => {
    renderApp(
      <CollapsibleRow id="row-a" title="A row">
        <input id="inner" aria-label="Inner" />
      </CollapsibleRow>,
    )
    const row = screen.getByRole("button", { name: "A row" })
    await userEvent.click(row) // opened once, so the control is mounted
    await userEvent.click(row)
    expect(screen.getByLabelText("Inner", { selector: "input" }).closest("[data-state=closed]")).toBeTruthy()
    act(() => toast.error("Couldn't save that", { show: "inner" }))
    await userEvent.click(screen.getByRole("button", { name: "Show" }))
    await waitFor(() => expect(document.activeElement).toBe(document.getElementById("inner")))
    expect(document.getElementById("inner")!.closest("[data-state=closed]")).toBeNull()
  })
})

describe("feedback code", () => {
  function Saves({ said }: { said: () => string }) {
    const save = useSaveMutation({ mutationFn: async () => "ok" }, { success: said })
    return (
      <>
        <button onClick={() => save.mutate()}>Go</button>
        <span>{save.status}</span>
      </>
    )
  }

  it("can't turn a save that worked into a failed one", async () => {
    const quiet = vi.spyOn(console, "error").mockImplementation(() => {})
    renderApp(
      <Saves
        said={() => {
          throw new Error("bad words")
        }}
      />,
    )
    await userEvent.click(screen.getByRole("button", { name: "Go" }))
    expect(await screen.findByText("success")).toBeTruthy()
    quiet.mockRestore()
  })
})
