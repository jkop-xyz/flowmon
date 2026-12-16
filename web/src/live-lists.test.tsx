// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it } from "vitest"

import { BarList, BarRow } from "@/components/bar-list"
import { Page } from "@/components/page"
import { Refreshing } from "@/components/refreshing"
import { Card, CardContent } from "@/components/ui/card"

afterEach(cleanup)

const row = (name: string, total: number) => (
  <BarRow key={name} label={name} total={total} received={total} sent={0} max={100} format={(n) => `${n}`} />
)
const names = () => screen.getAllByRole("listitem").map((li) => li.textContent!.replace(/\d+$/, ""))

function Card1({ rows, updatedAt }: { rows: [string, number][]; updatedAt?: number }) {
  return (
    <Card>
      <CardContent>
        <button>inside</button>
        <BarList updatedAt={updatedAt}>{rows.map(([n, t]) => row(n, t))}</BarList>
      </CardContent>
    </Card>
  )
}

describe("a ranked list that re-sorts on refresh", () => {
  it("re-sorts when nobody is looking", () => {
    const { rerender } = render(<Card1 rows={[["a", 50], ["b", 40]]} />)
    expect(names()).toEqual(["a", "b"])
    rerender(<Card1 rows={[["b", 60], ["a", 50]]} />)
    expect(names()).toEqual(["b", "a"])
  })

  it("holds its order while the pointer is in the card, keeps the figures current, and re-sorts after", () => {
    const { rerender, container } = render(<Card1 rows={[["a", 50], ["b", 40]]} updatedAt={Date.now()} />)
    const card = container.querySelector("[data-slot=card]")!
    fireEvent.pointerEnter(card)
    rerender(<Card1 rows={[["b", 60], ["a", 50]]} updatedAt={Date.now()} />)
    expect(names()).toEqual(["a", "b"])
    expect(screen.getByText("b").closest("li")!.textContent).toContain("60")
    expect(screen.getByText(/order held/)).toBeTruthy()
    fireEvent.pointerLeave(card)
    expect(names()).toEqual(["b", "a"])
    expect(screen.queryByText(/order held/)).toBeNull()
  })

  it("holds its order while focus is in the card", () => {
    const { rerender } = render(<Card1 rows={[["a", 50], ["b", 40]]} />)
    fireEvent.focusIn(screen.getByRole("button", { name: "inside" }))
    rerender(<Card1 rows={[["b", 60], ["a", 50]]} />)
    expect(names()).toEqual(["a", "b"])
    fireEvent.focusOut(screen.getByRole("button", { name: "inside" }), { relatedTarget: document.body })
    expect(names()).toEqual(["b", "a"])
  })

  it("puts a row that appears while held after the ones on show", () => {
    const { rerender, container } = render(<Card1 rows={[["a", 50], ["b", 40]]} />)
    fireEvent.pointerEnter(container.querySelector("[data-slot=card]")!)
    rerender(<Card1 rows={[["c", 90], ["b", 60], ["a", 50]]} />)
    expect(names()).toEqual(["a", "b", "c"])
  })

  it("says when it was refreshed", () => {
    render(<Card1 rows={[["a", 50]]} updatedAt={new Date(2026, 11, 16, 14, 2, 11).getTime()} />)
    expect(screen.getByText(/^Updated .*2:11|^Updated .*14:02:11/)).toBeTruthy()
  })
})

describe("data kept from the previous range", () => {
  const renderIn = (ui: React.ReactNode, at = "/?range=6h") => render(<MemoryRouter initialEntries={[at]}>{ui}</MemoryRouter>)

  it("a Card drains its colour and says what is loading", () => {
    const { container } = renderIn(<Card refreshing><CardContent>old figures</CardContent></Card>)
    expect(screen.getByText("Loading the last 6 hours…")).toBeTruthy()
    expect(container.querySelector("[data-slot=card]")!.className).toContain("stale")
    expect(container.querySelector("[aria-busy=true]")).not.toBeNull()
  })

  it("shows no note once the new figures are in", () => {
    const { container } = renderIn(<Card refreshing={false}><CardContent>new figures</CardContent></Card>)
    expect(screen.queryByText(/^Loading/)).toBeNull()
    expect(container.querySelector("[data-slot=card]")!.className).not.toContain("stale")
  })

  it("Refreshing wraps any block the same way, and names a window by its dates", () => {
    renderIn(<Refreshing loading><p>old table</p></Refreshing>, "/?from=2026-12-05T08:55:00Z&to=2026-12-05T09:04:00Z")
    expect(screen.getByText(/^Loading .*…$/)).toBeTruthy()
    expect(screen.getByText("old table").parentElement!.className).toContain("stale")
  })

  it("a Page keeps its title clear and drains what is under it", () => {
    renderIn(
      <Page refreshing>
        <p>old list</p>
      </Page>,
    )
    expect(screen.getByText("old list").parentElement!.className).toContain("stale")
    expect(screen.getByText("Loading the last 6 hours…")).toBeTruthy()
  })
})
