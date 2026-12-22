// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, useLocation } from "react-router"
import { afterEach, describe, expect, it, vi } from "vitest"

import { CollapsibleRow } from "@/components/collapsible-row"
import { TooltipProvider } from "@/components/ui/tooltip"

afterEach(cleanup)

function Row({ attention }: { attention: boolean }) {
  return (
    <MemoryRouter>
      <TooltipProvider>
        <CollapsibleRow title="Mail" attention={attention}>
          <p>Channel settings</p>
        </CollapsibleRow>
      </TooltipProvider>
    </MemoryRouter>
  )
}

const row = () => screen.getByRole("button", { name: "Mail" })

describe("a row that needs attention", () => {
  it("opens by itself each time it starts to need attention, while no one closed it", () => {
    const { rerender } = render(<Row attention={false} />)
    expect(row().getAttribute("aria-expanded")).toBe("false")
    rerender(<Row attention />)
    expect(row().getAttribute("aria-expanded")).toBe("true")
  })

  it("stays closed once closed by hand, however often the attention comes back", async () => {
    const { rerender } = render(<Row attention />)
    await userEvent.click(row())
    expect(row().getAttribute("aria-expanded")).toBe("false")
    for (let i = 0; i < 3; i++) {
      rerender(<Row attention={false} />)
      rerender(<Row attention />)
      expect(row().getAttribute("aria-expanded")).toBe("false")
    }
    await userEvent.click(row())
    expect(row().getAttribute("aria-expanded")).toBe("true")
  })
})

/** The address as the app sees it, to read what a row wrote there. */
function Address() {
  const { pathname, search, hash } = useLocation()
  return <output aria-label="Address">{pathname + search + hash}</output>
}

function AnchoredRows({ at }: { at: string }) {
  return (
    <MemoryRouter initialEntries={["/elsewhere", at]} initialIndex={1}>
      <TooltipProvider>
        <CollapsibleRow id="retention" title="Retention">
          <p>Retention settings</p>
        </CollapsibleRow>
        <CollapsibleRow id="backup" title="Backup">
          <p>Backup settings</p>
        </CollapsibleRow>
        <Address />
      </TooltipProvider>
    </MemoryRouter>
  )
}

const address = () => screen.getByRole("status", { name: "Address" }).textContent
const opened = (name: string) => screen.getByRole("button", { name }).getAttribute("aria-expanded") === "true"

describe("a row with an anchor", () => {
  it("writes its anchor as it is opened by hand, keeping the query, and clears it as it is closed", async () => {
    render(<AnchoredRows at="/settings?tab=x" />)
    await userEvent.click(screen.getByRole("button", { name: "Retention" }))
    expect(address()).toBe("/settings?tab=x#retention")
    await userEvent.click(screen.getByRole("button", { name: "Retention" }))
    expect(address()).toBe("/settings?tab=x")
  })

  it("leaves another row's anchor alone as it is closed", async () => {
    render(<AnchoredRows at="/settings" />)
    await userEvent.click(screen.getByRole("button", { name: "Retention" }))
    await userEvent.click(screen.getByRole("button", { name: "Backup" }))
    expect(address()).toBe("/settings#backup")
    await userEvent.click(screen.getByRole("button", { name: "Retention" }))
    expect(address()).toBe("/settings#backup")
  })

  it("reopens from its anchor, as on a reload or a shared link, with the focus on it", async () => {
    render(<AnchoredRows at="/settings#backup" />)
    expect(opened("Backup")).toBe(true)
    expect(opened("Retention")).toBe(false)
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Backup" })))
  })

  it("doesn't scroll to itself when it is the one that wrote the anchor", async () => {
    const scroll = vi.fn()
    Element.prototype.scrollIntoView = scroll
    try {
      render(<AnchoredRows at="/settings" />)
      await userEvent.click(screen.getByRole("button", { name: "Retention" }))
      await new Promise((r) => requestAnimationFrame(r))
      expect(scroll).not.toHaveBeenCalled()
    } finally {
      delete (Element.prototype as Partial<Element>).scrollIntoView
    }
  })
})
