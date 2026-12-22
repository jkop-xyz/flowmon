// @vitest-environment jsdom
import { cleanup, render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { CollapsibleRow } from "@/components/collapsible-row"
import { Section } from "@/components/page"

beforeEach(() => {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const renderSection = () =>
  render(
    <MemoryRouter>
      <Section
        title="Bandwidth"
        description="Traffic in and out."
        hintLabel="Bandwidth"
        hint="Each Flow is spread over its duration."
        hintDocs={{ href: "/guide/mikrotik" }}
      />
    </MemoryRouter>,
  )

describe("the info hint of a Section", () => {
  it("keeps the explanation out of sight until the button named for the heading is used", async () => {
    renderSection()
    expect(screen.getByText("Traffic in and out.")).toBeTruthy()
    expect(screen.queryByText(/spread over its duration/)).toBeNull()
    await userEvent.click(screen.getByRole("button", { name: "About Bandwidth" }))
    expect(screen.getByText(/spread over its duration/)).toBeTruthy()
    expect(screen.getByRole("link", { name: "Docs" }).getAttribute("href")).toBe("/guide/mikrotik")
  })

  it("opens from the keyboard, closes on Escape and puts focus back on the button", async () => {
    const user = userEvent.setup()
    renderSection()
    await user.tab()
    const button = screen.getByRole("button", { name: "About Bandwidth" })
    expect(document.activeElement).toBe(button)
    await user.keyboard("{Enter}")
    expect(screen.getByText(/spread over its duration/)).toBeTruthy()
    await user.keyboard("{Escape}")
    await waitFor(() => expect(screen.queryByText(/spread over its duration/)).toBeNull())
    expect(document.activeElement).toBe(button)
  })

  it("names a title-less section's hint by its hintLabel", () => {
    render(
      <MemoryRouter>
        <Section description="Where messages go." hint="More." hintLabel="Channels" />
      </MemoryRouter>,
    )
    expect(screen.getByRole("button", { name: "About Channels" })).toBeTruthy()
  })

  it("keeps the heading's name its title: the button sits beside the heading, not in it", () => {
    renderSection()
    expect(screen.getByRole("heading", { name: "Bandwidth" })).toBeTruthy()
    expect(screen.getByRole("heading", { name: "Bandwidth" }).querySelector("button")).toBeNull()
  })

  it("gives the open popover the same name as its button", async () => {
    renderSection()
    await userEvent.click(screen.getByRole("button", { name: "About Bandwidth" }))
    expect(screen.getByRole("dialog", { name: "About Bandwidth" })).toBeTruthy()
  })
})

describe("the info hint of a CollapsibleRow", () => {
  it("opens its text without opening or closing the row", async () => {
    render(
      <MemoryRouter>
        <CollapsibleRow title="Syslog" hint="Messages from routers and servers.">
          <p>Inside the row</p>
        </CollapsibleRow>
      </MemoryRouter>,
    )
    const row = screen.getByRole("button", { name: "Syslog" })
    expect(row.getAttribute("aria-expanded")).toBe("false")
    await userEvent.click(screen.getByRole("button", { name: "About Syslog" }))
    expect(screen.getByText("Messages from routers and servers.")).toBeTruthy()
    expect(row.getAttribute("aria-expanded")).toBe("false")
  })
})
