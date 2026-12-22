import { cleanup, screen, within } from "@testing-library/react"
import { expect } from "vitest"

import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

/**
 * Draws a table at DESKTOP and again at PHONE, and checks that each phone row's link goes where
 * a link in its desktop row goes. `draw` renders the page; `label` is the table's accessible name.
 */
export async function expectPhoneRowsLinkLikeDesktop(draw: () => void, label: string) {
  stubViewport(DESKTOP)
  draw()
  const table = await screen.findByRole("table", { name: label })
  const desktop = within(table)
    .getAllByRole("row")
    .slice(1)
    .map((row) =>
      within(row)
        .queryAllByRole("link")
        .map((a) => a.getAttribute("href")),
    )
  cleanup()

  stubViewport(PHONE)
  draw()
  const list = await screen.findByRole("list", { name: label })
  const phone = within(list)
    .getAllByRole("listitem")
    .map((li) => li.querySelector("[data-row-trigger]")?.getAttribute("href"))

  expect(phone.length).toBeGreaterThan(0)
  expect(phone).toHaveLength(desktop.length)
  phone.forEach((href, i) => {
    expect(href, `phone row ${i + 1} links somewhere`).toBeTruthy()
    expect(desktop[i], `desktop row ${i + 1} links where its phone row does`).toContain(href)
  })
}
