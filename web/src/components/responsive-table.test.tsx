// @vitest-environment jsdom
import { cleanup, render, screen, within } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, describe, expect, it, vi } from "vitest"

import { ResponsiveTable, type Column } from "@/components/responsive-table"
import { RowTitleLink } from "@/components/row-link"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

type Row = { name: string; kind: string; size: number }
const rows: Row[] = [
  { name: "alpha", kind: "file", size: 3 },
  { name: "beta", kind: "dir", size: 5 },
]

const columns: Column<Row, "name" | "size">[] = [
  { id: "name", header: "Name", sort: "name", cell: (r) => <RowTitleLink>{r.name}</RowTitleLink>, phone: "title" },
  { id: "kind", header: "Kind", cell: (r) => r.kind, phone: "detail" },
  { id: "size", header: "Size", sort: "size", numeric: true, cell: (r) => `${r.size} B`, phone: "value" },
  { id: "note", header: "Note", desktop: false, cell: (r) => `${r.name} note`, phone: "detail" },
]

function Table({ cols = columns }: { cols?: Column<Row, "name" | "size">[] }) {
  return (
    <MemoryRouter>
      <ResponsiveTable
        label="Things"
        rows={rows}
        rowKey={(r) => r.name}
        columns={cols}
        sort={{ by: { key: "size", asc: false }, onSort: () => {} }}
        open={(r) => ({ to: `/things/${r.name}` })}
      />
    </MemoryRouter>
  )
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("ResponsiveTable", () => {
  it("draws a desktop row from the columns, with the title linking to the row's place", () => {
    stubViewport(DESKTOP)
    render(<Table />)
    const table = screen.getByRole("table", { name: "Things" })
    expect(within(table).getAllByRole("columnheader").map((h) => h.textContent)).toEqual(["Name", "Kind", "Size"])
    const [, first] = within(table).getAllByRole("row")
    expect(within(first).getByRole("link", { name: "alpha" }).getAttribute("href")).toBe("/things/alpha")
    expect(within(first).getAllByRole("cell").map((c) => c.textContent)).toEqual(["alpha", "file", "3 B"])
  })

  it("draws a phone row from the same columns: title, value, details joined, the same link", () => {
    stubViewport(PHONE)
    render(<Table />)
    const [first] = within(screen.getByRole("list", { name: "Things" })).getAllByRole("listitem")
    const link = within(first).getByRole("link")
    expect(link.getAttribute("href")).toBe("/things/alpha")
    expect(link.textContent).toBe("alpha")
    expect(first.textContent).toContain("file · alpha note")
    expect(first.textContent).toContain("3 B")
    expect(screen.getByRole("button", { name: "Sort: Size, descending" })).toBeTruthy()
  })

  it("refuses a link or button in the title of a phone row that opens something", () => {
    stubViewport(PHONE)
    vi.spyOn(console, "error").mockImplementation(() => {})
    const bad: Column<Row, "name" | "size">[] = [{ ...columns[0], cell: (r) => <a href={`/elsewhere/${r.name}`}>{r.name}</a> }]
    // Each bad row throws; React gathers them into one AggregateError.
    const thrown = (() => {
      try {
        render(<Table cols={bad} />)
      } catch (e) {
        return e as AggregateError
      }
    })()
    expect(thrown?.errors.map(String)).toEqual([
      'Error: A list row that opens something holds <a> in its title: "alpha"',
      'Error: A list row that opens something holds <a> in its title: "beta"',
    ])
  })
})
