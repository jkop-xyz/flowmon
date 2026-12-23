// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { ChannelsTab } from "@/components/notification-channels"
import type { ChannelInput, ChannelWire as Channel } from "@/lib/api"
import { notificationChannelsQuery } from "@/lib/queries"
import { createQueryClient } from "@/lib/query-client"
import { digestOf } from "@/test/event-digest"

const json = (body: unknown) => new Response(JSON.stringify(body))
let channel: Channel
let puts: ChannelInput[]
/** What the list of Channels waits for before it answers. */
let onList: () => Promise<unknown>
/** What a save waits for before the server stores it. */
let onSave: () => Promise<unknown>
function holdSaves() {
  let release = () => {}
  const held = new Promise<void>((ok) => (release = ok))
  onSave = () => held
  return release
}
let made: Channel | undefined
let client: ReturnType<typeof createQueryClient>

beforeEach(() => {
  puts = []
  onList = async () => {}
  onSave = async () => {}
  made = undefined
  channel = {
    id: "ops",
    kind: "webhook",
    kindName: "Webhook",
    name: "Ops",
    enabled: true,
    settings: { url: "http://192.0.2.1" },
    secretsSet: [],
    created: "",
    updated: "",
  } as Channel
  Element.prototype.scrollIntoView = vi.fn()
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: false, media: query, addEventListener() {}, removeEventListener() {} }))
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string, init?: RequestInit) => {
      if (init?.method === "POST" && url === "/api/notifications/channels") {
        const { secrets: _, ...body } = JSON.parse(String(init.body)) as ChannelInput
        await onSave()
        made = { ...channel, ...body, id: "made" }
        return json(made)
      }
      if (init?.method === "PUT" && String(url).endsWith("/made")) {
        const { secrets: _, ...body } = JSON.parse(String(init.body)) as ChannelInput
        made = { ...made!, ...body }
        return json(made)
      }
      if (init?.method === "PUT") {
        await onSave()
        const { secrets: _, ...body } = JSON.parse(String(init.body)) as ChannelInput
        puts.push(JSON.parse(String(init.body)))
        channel = { ...channel, ...body }
        return json(channel)
      }
      if (url === "/api/auth/session") return json({ user: { username: "me", role: "admin", permissions: ["read", "channels:write"] } })
      if (url === "/api/notifications/channels") {
        await onList()
        return json(made ? [channel, made] : [channel])
      }
      if (url === "/api/notifications/kinds")
        return json([{ kind: "webhook", name: "Webhook", fields: [{ key: "url", label: "URL", type: "url", endpoint: true, required: true }] }])
      if (url === "/api/notifications/attention") return json(digestOf([]))
      if (url === "/api/settings") return json({ publicUrl: { value: "https://flowmon.example.net" } })
      return json([])
    }),
  )
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

async function edit() {
  await userEvent.click(await screen.findByRole("button", { name: "Edit" }))
  return within(await screen.findByRole("dialog", { name: /^Edit/ }))
}
const replace = async (el: HTMLElement, text: string) => {
  await userEvent.clear(el)
  await userEvent.type(el, text)
}
async function show() {
  client = createQueryClient()
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <ConfirmProvider>
          <ChannelsTab />
        </ConfirmProvider>
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await userEvent.click(await screen.findByRole("button", { name: /^Ops/ }))
}

it("opens with what was just saved, so a second save keeps the first", async () => {
  await show()
  let sheet = await edit()
  onList = () => new Promise(() => {}) // the refresh after the save is slow
  await replace(sheet.getByLabelText("URL"), "http://192.0.2.99")
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  sheet = await edit()
  await replace(sheet.getByLabelText("Name"), "Ops 2")
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await waitFor(() => expect(puts).toHaveLength(2))
  expect(puts[1]).toMatchObject({ name: "Ops 2", settings: { url: "http://192.0.2.99" } })
})

it("keeps edits through a poll, and has nothing to discard when only the poll changed something", async () => {
  await show()
  let sheet = await edit()
  await replace(sheet.getByLabelText("Name"), "Ops 2")
  const poll = () =>
    act(async () => {
      await client.refetchQueries({ queryKey: notificationChannelsQuery().queryKey })
      await new Promise((r) => setTimeout(r, 5))
    })
  channel = { ...channel, settings: { url: "http://192.0.2.50" } }
  await poll()
  expect(sheet.getByLabelText<HTMLInputElement>("Name").value).toBe("Ops 2")
  expect(sheet.getByLabelText<HTMLInputElement>("URL").value).toBe("http://192.0.2.50")
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await waitFor(() => expect(puts).toHaveLength(1))
  expect(puts[0]).toMatchObject({ name: "Ops 2", settings: { url: "http://192.0.2.50" } })

  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  sheet = await edit()
  channel = { ...channel, name: "Renamed" }
  await poll()
  await userEvent.click(sheet.getByRole("button", { name: "Cancel" }))
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(screen.queryByRole("alertdialog")).toBeNull()
})

it("stays open with what is typed while a save is under way, and asks before that is discarded", async () => {
  await show()
  const sheet = await edit()
  const release = holdSaves()
  await replace(sheet.getByLabelText("URL"), "http://192.0.2.99")
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await replace(sheet.getByLabelText("Name"), "Ops 2")
  release()
  await waitFor(() => expect(channel.settings.url).toBe("http://192.0.2.99"))
  await act(() => new Promise((r) => setTimeout(r, 30)))
  expect(sheet.getByLabelText<HTMLInputElement>("Name").value).toBe("Ops 2")
  expect(sheet.getByLabelText<HTMLInputElement>("URL").value).toBe("http://192.0.2.99")
  await userEvent.click(sheet.getByRole("button", { name: "Cancel" }))
  await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Keep editing" }))
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(puts.map((p) => [p.name, p.settings.url])).toEqual([["Ops", "http://192.0.2.99"], ["Ops 2", "http://192.0.2.99"]])
})

it("goes on as the new Channel's form when more is typed while it is being added", async () => {
  await show()
  await userEvent.click(screen.getByRole("button", { name: /^Add/ }))
  const sheet = within(await screen.findByRole("dialog"))
  const release = holdSaves()
  await userEvent.type(sheet.getByLabelText("URL"), "http://192.0.2.7")
  await userEvent.click(sheet.getByRole("button", { name: "Add" }))
  await replace(sheet.getByLabelText("Name"), "Pager")
  release()
  await screen.findByRole("dialog", { name: "Edit Webhook" })
  expect(document.activeElement).toBe(sheet.getByLabelText("Name"))
  expect(sheet.getByLabelText<HTMLInputElement>("Name").value).toBe("Pager")
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull())
  expect(made).toMatchObject({ id: "made", name: "Pager", settings: { url: "http://192.0.2.7" } })
})

it("leaves another Channel's sheet open when a save started before it is done", async () => {
  await show()
  let sheet = await edit()
  const release = holdSaves()
  await replace(sheet.getByLabelText("URL"), "http://192.0.2.99")
  await userEvent.click(sheet.getByRole("button", { name: "Save" }))
  await userEvent.click(sheet.getByRole("button", { name: "Cancel" }))
  await userEvent.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Discard" }))
  await userEvent.click(await screen.findByRole("button", { name: /^Add/ }))
  sheet = within(await screen.findByRole("dialog"))
  await replace(sheet.getByLabelText("Name"), "Pager")
  release()
  await waitFor(() => expect(channel.settings.url).toBe("http://192.0.2.99"))
  await act(() => new Promise((r) => setTimeout(r, 30)))
  expect(sheet.getByLabelText<HTMLInputElement>("Name").value).toBe("Pager")
})
