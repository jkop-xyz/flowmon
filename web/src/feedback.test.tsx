// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { useState, type ReactNode } from "react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ChangePasswordForm } from "@/components/change-password-form"
import { ClassificationHistory } from "@/components/classification-history"
import { LearningPeriodCard } from "@/components/collection-settings"
import { ConfirmProvider } from "@/components/confirm-dialog"
import { GuardedSheet } from "@/components/guarded-sheet"
import { Toaster } from "@/components/toaster"
import { SheetContent, SheetTitle } from "@/components/ui/sheet"
import { useDraft } from "@/hooks/use-draft"
import { createQueryClient, useSaveMutation } from "@/lib/query-client"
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
  it("goes back to the saved value on failure and says so", async () => {
    const settings = { learningDays: 7 }
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) =>
      init?.method === "PUT" ? json({ error: "the store is read-only" }, 500) : json(settings),
    )
    renderApp(<LearningPeriodCard />)
    const input = await screen.findByLabelText("Days")
    await userEvent.clear(input)
    await userEvent.type(input, "30")
    await userEvent.tab()
    expect((await screen.findAllByText(/the store is read-only/)).length).toBe(2) // on the card and in the toast
    await waitFor(() => expect((input as HTMLInputElement).value).toBe("7"))
  })

  it("saves on leaving the field and says Saved", async () => {
    let learningDays = 7
    fetchMock.mockImplementation(async (_url: string, init?: RequestInit) => {
      if (init?.method === "PUT") learningDays = JSON.parse(init.body as string).learningDays
      return json({ learningDays })
    })
    renderApp(<LearningPeriodCard />)
    const input = await screen.findByLabelText("Days")
    await userEvent.clear(input)
    await userEvent.type(input, "30")
    await userEvent.tab()
    expect(await screen.findByText("Learning period saved.")).toBeTruthy()
  })
})
