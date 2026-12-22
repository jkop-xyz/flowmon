// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { useState } from "react"
import { afterEach, describe, expect, it } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { GuardedSheet } from "@/components/guarded-sheet"
import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { closeFocus } from "@/lib/focus-return"
import { useDraft } from "@/hooks/use-draft"
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet"

afterEach(() => {
  cleanup()
  // closeFocus's tests write the DOM by hand, which cleanup doesn't remove.
  document.body.innerHTML = ""
})

type Kind = "dialog" | "sheet"

/** A row with a button that opens a dialog or sheet by state, as most of the app does: no Trigger. */
function Row({ kind }: { kind: Kind }) {
  const [open, setOpen] = useState(false)
  const [rows, setRows] = useState(["row"])
  const close = () => setOpen(false)
  return (
    <>
      <main id="main" tabIndex={-1}>
        {rows.map((r) => (
          <Button key={r} onClick={() => setOpen(true)}>
            Edit {r}
          </Button>
        ))}
      </main>
      {kind === "dialog" ? (
        <Dialog open={open} onOpenChange={setOpen}>
          <DialogContent>
            <DialogTitle>Edit</DialogTitle>
            <DialogDescription>Change it.</DialogDescription>
            <Button onClick={close}>Done</Button>
            <Button onClick={() => (setRows([]), close())}>Delete it</Button>
          </DialogContent>
        </Dialog>
      ) : (
        <Sheet open={open} onOpenChange={setOpen}>
          <SheetContent>
            <SheetTitle>Edit</SheetTitle>
            <SheetDescription>Change it.</SheetDescription>
            <Button onClick={close}>Done</Button>
            <Button onClick={() => (setRows([]), close())}>Delete it</Button>
          </SheetContent>
        </Sheet>
      )}
    </>
  )
}

describe.each<Kind>(["dialog", "sheet"])("a %s opened by state", (kind) => {
  it("gives focus back to the button that opened it", async () => {
    const user = userEvent.setup()
    render(<Row kind={kind} />)
    const opener = screen.getByRole("button", { name: "Edit row" })
    await user.click(opener)
    await user.click(await screen.findByRole("button", { name: "Done" }))
    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it("gives focus back on Escape too", async () => {
    const user = userEvent.setup()
    render(<Row kind={kind} />)
    const opener = screen.getByRole("button", { name: "Edit row" })
    await user.click(opener)
    await screen.findByRole("button", { name: "Done" })
    await user.keyboard("{Escape}")
    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it("puts focus on the page, not the body, when the opener is gone", async () => {
    const user = userEvent.setup()
    render(<Row kind={kind} />)
    await user.click(screen.getByRole("button", { name: "Edit row" }))
    await user.click(await screen.findByRole("button", { name: "Delete it" }))
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("main")))
  })
})

function GuardedRow() {
  const [open, setOpen] = useState(false)
  return (
    <ConfirmProvider>
      <main id="main" tabIndex={-1}>
        <Button onClick={() => setOpen(true)}>Add Rule</Button>
      </main>
      {open && (
        <GuardedSheet thing="Rule" onClose={() => setOpen(false)}>
          <SheetContent>
            <SheetTitle>Rule</SheetTitle>
            <SheetDescription>Change it.</SheetDescription>
            <DraftField />
          </SheetContent>
        </GuardedSheet>
      )}
    </ConfirmProvider>
  )
}
function DraftField() {
  const [name, setName] = useState("")
  useDraft({ name })
  return <input aria-label="Name" value={name} onChange={(e) => setName(e.target.value)} />
}

describe("a sheet with a draft", () => {
  async function dirty() {
    const user = userEvent.setup()
    render(<GuardedRow />)
    const opener = screen.getByRole("button", { name: "Add Rule" })
    await user.click(opener)
    await user.type(await screen.findByLabelText("Name"), "x")
    await user.keyboard("{Escape}")
    return { user, opener }
  }

  it("gives focus back to its opener after Discard", async () => {
    const { user, opener } = await dirty()
    await user.click(await screen.findByRole("button", { name: "Discard" }))
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(opener))
  })

  it("keeps focus in the sheet after Keep editing", async () => {
    const { user } = await dirty()
    await user.click(await screen.findByRole("button", { name: "Keep editing" }))
    await waitFor(() => expect(screen.getByRole("dialog").contains(document.activeElement)).toBe(true))
  })
})

describe("closeFocus", () => {
  it("treats focus still inside a dialog as on its way out", () => {
    document.body.innerHTML = '<button id="opener">Add Rule</button><div role="alertdialog"><button id="discard">Discard</button></div>'
    const opener = document.getElementById("opener") as HTMLElement
    document.getElementById("discard")?.focus()
    const event = new Event("focus", { cancelable: true })
    closeFocus(event, opener)
    expect(document.activeElement).toBe(opener)
    expect(event.defaultPrevented).toBe(true)
  })

  it("leaves focus that someone moved to the page on purpose", () => {
    document.body.innerHTML = '<button id="opener">Add Rule</button><h1 id="h" tabindex="-1">Devices</h1>'
    const heading = document.getElementById("h") as HTMLElement
    heading.focus()
    closeFocus(new Event("focus", { cancelable: true }), document.getElementById("opener"))
    expect(document.activeElement).toBe(heading)
  })
})
