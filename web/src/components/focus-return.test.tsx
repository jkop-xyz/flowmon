// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { useState } from "react"
import { afterEach, describe, expect, it } from "vitest"

import { Button } from "@/components/ui/button"
import { Dialog, DialogContent, DialogDescription, DialogTitle } from "@/components/ui/dialog"
import { Sheet, SheetContent, SheetDescription, SheetTitle } from "@/components/ui/sheet"

afterEach(cleanup)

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
