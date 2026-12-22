// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it } from "vitest"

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
