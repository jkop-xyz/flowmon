// @vitest-environment jsdom
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { InterfacesSection } from "@/components/interfaces-section"
import { TooltipProvider } from "@/components/ui/tooltip"
import type { InterfacesResponse, InterfaceView } from "@/lib/api"
import { interfacesQuery } from "@/lib/queries"
import { createQueryClient } from "@/lib/query-client"
import { DESKTOP, stubViewport } from "@/test/viewport"

const address = "198.51.100.1"
const iface = (index: number, more: Partial<InterfaceView> = {}): InterfaceView => ({
  index,
  name: `ether${index}`,
  source: "snmp",
  role: "",
  suggestedWan: false,
  flowsIn: 0,
  flowsOut: 0,
  bytesIn: 0,
  bytesOut: 0,
  remoteIn: 0,
  ...more,
})

let client: QueryClient
/** What the server holds. Saves change it, as the real one does. */
let server: InterfacesResponse
let puts: { path: string; body: unknown }[]
/** Set to make the server refuse saves, or hold them until it resolves. */
let onPut: () => Promise<void>
let pollFails: boolean

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

beforeEach(() => {
  stubViewport(DESKTOP)
  puts = []
  onPut = async () => {}
  pollFails = false
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  Element.prototype.scrollIntoView = vi.fn()
  Element.prototype.hasPointerCapture = vi.fn(() => false)
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method !== "PUT") return pollFails ? json({ error: "the store is busy" }, 500) : json(server)
      const body = JSON.parse(String(init.body))
      puts.push({ path: String(url).split(`${encodeURIComponent(address)}/`)[1], body })
      try {
        await onPut()
      } catch (e) {
        return json({ error: (e as Error).message }, 500)
      }
      const named = /interfaces\/(\d+)$/.exec(url)
      server = {
        ...server,
        classificationMode: body.classificationMode ?? server.classificationMode,
        interfaces: server.interfaces.map((i) => ({
          ...i,
          ...(named ? (Number(named[1]) === i.index ? { name: body.name.trim(), source: "user" } : {}) : { role: body.indexRoles[i.index] ?? "" }),
        })),
      }
      return json(server)
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function serve(interfaces: InterfaceView[], more: Partial<InterfacesResponse> = {}) {
  server = {
    classificationMode: "address",
    hasInterfaceNumbers: true,
    interfaces,
    changes: [],
    reprocess: { running: false, daysDone: 0, flows: 0 },
    reprocessFrom: new Date(0).toISOString(),
    ...more,
  }
}

/** The next poll, with what the server holds by then. */
const poll = (interfaces?: InterfaceView[], more: Partial<InterfacesResponse> = {}) =>
  act(async () => {
    server = { ...server, interfaces: interfaces ?? server.interfaces, ...more }
    await client.refetchQueries({ queryKey: interfacesQuery(address).queryKey })
    // Query tells its observers on the next timer.
    await new Promise((r) => setTimeout(r, 5))
  })

async function show(setup = false) {
  client = createQueryClient()
  const view = render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <TooltipProvider>
          <InterfacesSection address={address} setup={setup} />
        </TooltipProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await screen.findByRole("textbox", { name: "Name of interface 1" })
  return view
}

const nameOf = (index: number) => screen.getByRole<HTMLInputElement>("textbox", { name: `Name of interface ${index}` })
const roleOf = (index: number) => screen.getByRole("combobox", { name: `Role of interface ${index}` }).textContent
async function pick(index: number, role: string) {
  await userEvent.click(screen.getByRole("combobox", { name: `Role of interface ${index}` }))
  await userEvent.click(await screen.findByRole("option", { name: role }))
}
/** Long enough for a save nobody asked for to go out. */
const settle = () => act(() => new Promise((r) => setTimeout(r, 30)))

describe("an Interface's name", () => {
  it("follows the server while nobody types, and is never saved by leaving the field or the page", async () => {
    serve([iface(1)])
    const { unmount } = await show()
    await poll([iface(1, { name: "wan-fiber" })])
    expect(nameOf(1).value).toBe("wan-fiber")
    await userEvent.click(nameOf(1))
    await userEvent.tab()
    unmount()
    await settle()
    expect(puts).toEqual([])
  })

  it("counts text typed and taken back as nothing typed", async () => {
    serve([iface(1)])
    const { unmount } = await show()
    await userEvent.type(nameOf(1), "x{Backspace}")
    await poll([iface(1, { name: "wan-fiber" })])
    expect(nameOf(1).value).toBe("wan-fiber")
    unmount()
    await settle()
    expect(puts).toEqual([])
  })

  it("keeps what is being typed when a poll brings a new name, then saves it once", async () => {
    serve([iface(1), iface(2)])
    await show()
    await userEvent.type(nameOf(1), "-fib")
    await poll([iface(1, { name: "wan-fiber" }), iface(2), iface(3)])
    expect(nameOf(1).value).toBe("ether1-fib")
    expect(document.activeElement).toBe(nameOf(1))
    expect(puts).toEqual([])
    await userEvent.type(nameOf(1), "er{Enter}")
    await userEvent.tab()
    await waitFor(() => expect(server.interfaces[0].name).toBe("ether1-fiber"))
    await settle()
    expect(puts).toEqual([{ path: "interfaces/1", body: { name: "ether1-fiber" } }])
    // Saved, the field follows the server again.
    await poll([iface(1, { name: "renamed-elsewhere" }), iface(2)])
    expect(nameOf(1).value).toBe("renamed-elsewhere")
  })

  it("keeps the text of a save that failed, and tries it again", async () => {
    serve([iface(1)])
    await show()
    onPut = () => Promise.reject(new Error("couldn't save the name"))
    await userEvent.type(nameOf(1), "-wan{Enter}")
    expect(await screen.findByText("couldn't save the name")).toBeTruthy()
    await poll()
    expect(nameOf(1).value).toBe("ether1-wan")
    onPut = async () => {}
    await userEvent.type(nameOf(1), "{Enter}")
    await waitFor(() => expect(server.interfaces[0].name).toBe("ether1-wan"))
    await waitFor(() => expect(screen.queryByText("couldn't save the name")).toBeNull())
  })

  it("is saved once on the way out when typed and not yet saved", async () => {
    serve([iface(1), iface(2)])
    const { unmount } = await show()
    let release = () => {}
    onPut = () => new Promise((r) => (release = r))
    await userEvent.type(nameOf(1), "-wan{Enter}")
    await userEvent.type(nameOf(2), "-lan")
    unmount()
    await settle()
    release()
    onPut = async () => {}
    await waitFor(() => expect(puts).toHaveLength(2))
    await settle()
    expect(puts).toEqual([
      { path: "interfaces/1", body: { name: "ether1-wan" } },
      { path: "interfaces/2", body: { name: "ether2-lan" } },
    ])
  })

  it("says a save failed under its own field until that name is saved, whatever else is", async () => {
    serve([iface(1), iface(2)])
    await show()
    onPut = () => Promise.reject(new Error("couldn't save the name"))
    await userEvent.type(nameOf(1), "-wan")
    await userEvent.tab()
    expect(await screen.findByText("couldn't save the name")).toBeTruthy()
    onPut = async () => {}
    await userEvent.type(nameOf(2), "-lan{Enter}")
    await waitFor(() => expect(server.interfaces[1].name).toBe("ether2-lan"))
    await settle()
    expect(nameOf(1).value).toBe("ether1-wan")
    expect(screen.getByText("couldn't save the name")).toBeTruthy()
    await userEvent.type(nameOf(1), "{Enter}")
    await waitFor(() => expect(server.interfaces[0].name).toBe("ether1-wan"))
    await waitFor(() => expect(screen.queryByText("couldn't save the name")).toBeNull())
  })

  it("counts text taken back after a poll renamed the Interface as nothing typed", async () => {
    serve([iface(1)])
    await show()
    await userEvent.type(nameOf(1), "x")
    await poll([iface(1, { name: "wan-fiber" })])
    await userEvent.type(nameOf(1), "{Backspace}")
    expect(nameOf(1).value).toBe("wan-fiber")
    await userEvent.tab()
    await settle()
    expect(puts).toEqual([])
  })

  it("goes back to the old name when that is typed while the new one is being saved", async () => {
    serve([iface(1)])
    await show()
    let release = () => {}
    onPut = () => new Promise((r) => (release = r))
    await userEvent.type(nameOf(1), "x{Enter}")
    await waitFor(() => expect(puts).toHaveLength(1))
    await userEvent.type(nameOf(1), "{Backspace}")
    await userEvent.tab()
    onPut = async () => {}
    release()
    await waitFor(() => expect(puts).toHaveLength(2))
    await settle()
    expect(server.interfaces[0].name).toBe("ether1")
    expect(nameOf(1).value).toBe("ether1")
  })

  it("isn't saved half typed when its Interface disappears, and is still there when it comes back", async () => {
    serve([iface(1), iface(2)])
    const { unmount } = await show()
    await userEvent.type(nameOf(2), "-l")
    await poll([iface(1)])
    expect(screen.queryByRole("textbox", { name: "Name of interface 2" })).toBeNull()
    expect(puts).toEqual([])
    await poll([iface(1), iface(2)])
    expect(nameOf(2).value).toBe("ether2-l")
    await poll([iface(1)])
    unmount()
    await settle()
    expect(puts).toEqual([])
  })
})

describe("picked Interface Roles", () => {
  const waiting = (index: number, more: Partial<InterfaceView> = {}) => iface(index, { name: "", source: "", ...more })

  it("outlive a new Interface in setup, with the half-typed name", async () => {
    serve([waiting(1, { suggestedWan: true }), waiting(2)], { classificationMode: "interface" })
    await show(true)
    expect(roleOf(1)).toBe("WAN")
    await pick(1, "No role")
    await pick(2, "WAN")
    await userEvent.type(nameOf(2), "fib")
    await poll([waiting(1, { suggestedWan: true }), waiting(2), waiting(3)])
    expect([roleOf(1), roleOf(2), roleOf(3)]).toEqual(["No role", "WAN", "No role"])
    expect(nameOf(2).value).toBe("fib")
    expect(puts).toEqual([])
    await userEvent.click(screen.getByRole("button", { name: "Save and continue" }))
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts).toContainEqual({ path: "classification", body: { classificationMode: "interface", indexRoles: { "1": "", "2": "wan", "3": "" } } })
    expect(puts).toContainEqual({ path: "interfaces/2", body: { name: "fib" } })
  })

  it("keep the suggested WAN once another role is picked, and take no later suggestion", async () => {
    serve([waiting(1, { suggestedWan: true }), waiting(2), waiting(3)], { classificationMode: "interface" })
    await show(true)
    // Untouched, the pick follows the suggestion.
    await poll([waiting(1), waiting(2, { suggestedWan: true }), waiting(3)])
    expect([roleOf(1), roleOf(2)]).toEqual(["No role", "WAN"])
    await pick(3, "LAN")
    await poll([waiting(1, { suggestedWan: true }), waiting(2), waiting(3)])
    expect([roleOf(1), roleOf(2), roleOf(3)]).toEqual(["No role", "WAN", "LAN"])
  })

  it("count one picked and taken back as nothing picked", async () => {
    serve([iface(1), iface(2)])
    await show()
    await pick(1, "WAN")
    await pick(1, "No role")
    await poll([iface(1, { role: "lan" }), iface(2)])
    expect(roleOf(1)).toBe("LAN")
    expect(screen.getByRole<HTMLButtonElement>("button", { name: "Save classification" }).disabled).toBe(true)
  })

  it("stay with the mode on the details page while polls bring other changes, until they are saved", async () => {
    serve([iface(1), iface(2)])
    await show()
    await pick(1, "WAN")
    await userEvent.click(screen.getByRole("radio", { name: /By interface/ }))
    await poll([iface(1), iface(2, { role: "lan" }), iface(3)])
    expect([roleOf(1), roleOf(2), roleOf(3)]).toEqual(["WAN", "LAN", "No role"])
    expect(screen.getByRole("radio", { name: /By interface/ }).getAttribute("aria-checked")).toBe("true")
    await userEvent.click(screen.getByRole("button", { name: "Save classification" }))
    await waitFor(() => expect(puts).toHaveLength(1))
    expect(puts[0].body).toEqual({ classificationMode: "interface", indexRoles: { "1": "wan", "2": "lan", "3": "" } })
    // Saved, they follow the server again.
    await settle()
    await poll([iface(1), iface(2, { role: "wan" })], { classificationMode: "address" })
    expect([roleOf(1), roleOf(2)]).toEqual(["No role", "WAN"])
    expect(screen.getByRole("radio", { name: /By address/ }).getAttribute("aria-checked")).toBe("true")
  })

  it("stay after a save that failed and a poll that failed", async () => {
    serve([iface(1), iface(2)])
    await show()
    await pick(1, "WAN")
    await userEvent.type(nameOf(2), "-l")
    onPut = () => Promise.reject(new Error("couldn't save the roles"))
    pollFails = true
    await userEvent.click(screen.getByRole("button", { name: "Save classification" }))
    expect(await screen.findAllByText("couldn't save the roles")).toBeTruthy()
    await act(async () => {
      await client.refetchQueries({ queryKey: interfacesQuery(address).queryKey }, { throwOnError: false })
    })
    expect(await screen.findByText("the store is busy", undefined, { timeout: 3000 })).toBeTruthy()
    expect(roleOf(1)).toBe("WAN")
    expect(nameOf(2).value).toBe("ether2-l")
  })

  it("go with the typed names when the Exporter gives their numbers to other Interfaces", async () => {
    serve([iface(1, { name: "lan", role: "lan" }), iface(2, { name: "wan-fiber" }), iface(3)])
    const { unmount } = await show()
    await pick(2, "WAN")
    await pick(3, "Tunnel")
    await userEvent.type(nameOf(1), "-x")
    await poll([iface(1, { name: "wan-fiber" }), iface(2, { name: "lan", role: "lan" }), iface(3)])
    expect([roleOf(1), roleOf(2), roleOf(3)]).toEqual(["No role", "LAN", "Tunnel"])
    expect([nameOf(1).value, nameOf(2).value]).toEqual(["wan-fiber", "lan"])
    unmount()
    await settle()
    expect(puts).toEqual([])
  })

  it("go when another Interface takes the number and the one they were for isn't listed", async () => {
    serve([iface(1, { name: "lan", role: "lan" }), iface(2, { name: "wan-fiber" })])
    await show()
    await pick(2, "WAN")
    await poll([iface(1, { name: "guest" }), iface(2, { name: "lan", role: "lan" })])
    expect(roleOf(2)).toBe("LAN")
  })

  it("stay when their Interface is only renamed, and still go if it is numbered anew after that", async () => {
    serve([iface(1), iface(2)])
    await show()
    await pick(2, "WAN")
    await poll([iface(1), iface(2, { name: "wan-fiber" })])
    expect(roleOf(2)).toBe("WAN")
    await poll([iface(1, { name: "wan-fiber" }), iface(2, { name: "ether1" })])
    expect([roleOf(1), roleOf(2)]).toEqual(["No role", "No role"])
  })

  it("aren't put back by a name's answer that was made before they were saved", async () => {
    serve([waiting(1, { suggestedWan: true }), waiting(2)], { classificationMode: "interface" })
    await show(true)
    await pick(1, "No role")
    await pick(2, "WAN")
    // The name's answer is held back, and nothing is fetched after it, so only the saves' own answers show.
    const real = vi.mocked(fetch).getMockImplementation()!
    let answer = () => {}
    let answered = false
    vi.mocked(fetch).mockImplementation(async (url, init) => {
      if (init?.method !== "PUT") return answered ? new Promise(() => {}) : real(url, init)
      const r = await real(url, init)
      if (String(url).endsWith("interfaces/2")) {
        await new Promise<void>((ok) => (answer = ok))
        answered = true
      }
      return r
    })
    await userEvent.type(nameOf(2), "fib")
    await userEvent.click(screen.getByRole("button", { name: "Save and continue" }))
    await settle()
    answer()
    await waitFor(() => expect(server.interfaces.map((i) => i.role)).toEqual(["", "wan"]))
    await settle()
    expect([roleOf(1), roleOf(2)]).toEqual(["No role", "WAN"])
    expect(nameOf(2).value).toBe("fib")
  })

  it("changed while a save is under way stay, also one put back to how it was", async () => {
    serve([iface(1), iface(2)])
    await show()
    await pick(1, "WAN")
    let release = () => {}
    onPut = () => new Promise((r) => (release = r))
    await userEvent.click(screen.getByRole("button", { name: "Save classification" }))
    await waitFor(() => expect(puts).toHaveLength(1))
    await pick(1, "No role")
    await pick(2, "LAN")
    onPut = async () => {}
    release()
    await settle()
    expect([roleOf(1), roleOf(2)]).toEqual(["No role", "LAN"])
    await userEvent.click(screen.getByRole("button", { name: "Save classification" }))
    await waitFor(() => expect(puts).toHaveLength(2))
    expect(puts[1].body).toMatchObject({ indexRoles: { "1": "", "2": "lan" } })
  })

  it("aren't put back by a poll that left before the save", async () => {
    serve([iface(1), iface(2)])
    await show()
    const before = server
    let answer = () => {}
    vi.mocked(fetch).mockImplementationOnce(() => new Promise((r) => (answer = () => r(json(before)))))
    void client.refetchQueries({ queryKey: interfacesQuery(address).queryKey })
    await pick(1, "WAN")
    await userEvent.click(screen.getByRole("button", { name: "Save classification" }))
    await waitFor(() => expect(puts).toHaveLength(1))
    answer()
    await settle()
    expect(roleOf(1)).toBe("WAN")
  })
})

it("keeps one table while Interfaces come and go", async () => {
  serve([iface(1)])
  await show()
  const table = screen.getByRole("table")
  await poll([iface(1), iface(2)])
  expect(screen.getByRole("table")).toBe(table)
  expect(within(table).getAllByRole("textbox")).toHaveLength(2)
})
