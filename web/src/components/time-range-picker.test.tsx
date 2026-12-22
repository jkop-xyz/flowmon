// @vitest-environment jsdom
import { onlineManager, QueryClient, QueryClientProvider, useQuery } from "@tanstack/react-query"
import { act, cleanup, render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter, useLocation, useNavigate } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConnectionPill } from "@/components/connection-pill"
import { TimeRangePicker } from "@/components/time-range-picker"
import { formatWindow } from "@/lib/format"
import { parseTimeRange, pollEvery, useTimeRange, windowSearch } from "@/lib/time-range"

function Where() {
  const { pathname, search } = useLocation()
  const navigate = useNavigate()
  return (
    <>
      <output aria-label="where">{pathname + search}</output>
      <button onClick={() => void navigate(-1)}>Go back</button>
    </>
  )
}

function renderPicker(search: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={["/before", `/${search}`]} initialIndex={1}>
        <Where />
        <TimeRangePicker />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

const where = () => screen.getByLabelText("where").textContent!
const params = () => new URLSearchParams(where().split("?")[1] ?? "")
const open = async (user: ReturnType<typeof userEvent.setup>) => {
  await user.click(screen.getByRole("button", { name: /^Time range/ }))
  return screen.findByRole("group", { name: "More" })
}

beforeEach(() => {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe("the time range picker", () => {
  it("names the preset, or the window plainly", () => {
    renderPicker("?range=6h")
    expect(screen.getByRole("button", { name: "Time range: Last 6 hours" })).toBeTruthy()
    cleanup()
    const from = new Date()
    from.setHours(0, 0, 0, 0)
    const to = new Date(from.getTime() + 600_000)
    renderPicker(windowSearch("", from, to))
    // The times follow the runtime's locale (24-hour here, "12:00 AM" on CI), so the expected text is built with it.
    const today = `Today ${formatWindow(from, to).split(", ")[1]}`
    expect(screen.getByRole("button", { name: `Time range: ${today}` })).toBeTruthy()
    cleanup()
    renderPicker("?from=2026-12-16T17:00:00Z&to=2026-12-16T17:10:00Z")
    const past = formatWindow(new Date("2026-12-16T17:00:00Z"), new Date("2026-12-16T17:10:00Z"))
    expect(past).not.toMatch(/Today/)
    expect(screen.getByRole("button", { name: `Time range: ${past}` })).toBeTruthy()
  })

  it("picks a preset, which replaces a window", async () => {
    const user = userEvent.setup()
    renderPicker("?from=2026-12-16T17:00:00Z&to=2026-12-16T17:10:00Z&tab=activity")
    await open(user)
    await user.click(screen.getByRole("button", { name: "Last 24 hours" }))
    expect(where()).toBe("/?tab=activity&range=24h")
  })

  describe("Custom…", () => {
    const fill = async (user: ReturnType<typeof userEvent.setup>, from: string, to: string) => {
      if (!screen.queryByLabelText("From")) await user.click(screen.getByRole("button", { name: "Custom…" }))
      const f = screen.getByLabelText("From")
      const t = screen.getByLabelText("To")
      await user.clear(f)
      await user.type(f, from)
      await user.clear(t)
      await user.type(t, to)
    }
    const local = (offsetMs: number) => {
      const d = new Date(Date.now() + offsetMs)
      const pad = (n: number) => String(n).padStart(2, "0")
      return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
    }

    it("writes ?from=&to= from two local times, as one history entry", async () => {
      const user = userEvent.setup()
      renderPicker("?range=1h&tab=activity")
      await open(user)
      await fill(user, "2026-12-16T17:00", "2026-12-16T17:10")
      await user.click(screen.getByRole("button", { name: "Show this window" }))
      expect(new Date(params().get("from")!).getTime()).toBe(new Date(2026, 11, 16, 17, 0).getTime())
      expect(new Date(params().get("to")!).getTime()).toBe(new Date(2026, 11, 16, 17, 10).getTime())
      expect(params().get("range")).toBeNull()
      expect(params().get("tab")).toBe("activity")
      await user.click(screen.getByRole("button", { name: "Go back" }))
      expect(where()).toBe("/?range=1h&tab=activity")
    })

    it("says what is wrong at the field, and writes nothing", async () => {
      const user = userEvent.setup()
      renderPicker("?range=1h")
      await open(user)
      await fill(user, "2026-12-16T17:10", "2026-12-16T17:00")
      await user.click(screen.getByRole("button", { name: "Show this window" }))
      expect(screen.getByText("The end must be after the start")).toBeTruthy()
      expect(screen.getByLabelText("To").getAttribute("aria-invalid")).toBe("true")
      expect(document.activeElement).toBe(screen.getByLabelText("To"))
      expect(where()).toBe("/?range=1h")

      await fill(user, "2026-12-16T17:00", local(2 * 3600_000))
      await user.click(screen.getByRole("button", { name: "Show this window" }))
      expect(screen.getByText("The end can't be in the future")).toBeTruthy()
      expect(where()).toBe("/?range=1h")
    })

    it("asks for both times", async () => {
      const user = userEvent.setup()
      renderPicker("?range=1h")
      await open(user)
      await user.click(screen.getByRole("button", { name: "Custom…" }))
      await user.clear(screen.getByLabelText("From"))
      await user.click(screen.getByRole("button", { name: "Show this window" }))
      expect(screen.getByText("Enter a start time")).toBeTruthy()
      expect(document.activeElement).toBe(screen.getByLabelText("From"))
    })
  })

  describe("Zoom out", () => {
    it("steps a preset to the next larger one", async () => {
      const user = userEvent.setup()
      renderPicker("?range=1h")
      await open(user)
      await user.click(screen.getByRole("button", { name: "Zoom out" }))
      expect(where()).toBe("/?range=6h")
    })

    it("is not offered at the longest preset", async () => {
      const user = userEvent.setup()
      renderPicker("?range=90d")
      const more = await open(user)
      expect((within(more).getByRole("button", { name: "Zoom out" }) as HTMLButtonElement).disabled).toBe(true)
    })

    it("doubles a custom window around its middle, as one history entry", async () => {
      const user = userEvent.setup()
      renderPicker("?from=2026-12-16T08:00:00Z&to=2026-12-16T09:00:00Z&tab=activity")
      await open(user)
      await user.click(screen.getByRole("button", { name: "Zoom out" }))
      expect(params().get("from")).toBe("2026-12-16T07:30:00Z")
      expect(params().get("to")).toBe("2026-12-16T09:30:00Z")
      expect(params().get("tab")).toBe("activity")
      await user.click(screen.getByRole("button", { name: "Go back" }))
      expect(params().get("from")).toBe("2026-12-16T08:00:00Z")
    })
  })

  describe("Back to live", () => {
    it("is not offered for a preset", async () => {
      const user = userEvent.setup()
      renderPicker("?range=1h")
      const more = await open(user)
      expect(within(more).queryByRole("button", { name: /Back to live/ })).toBeNull()
    })

    it("returns a window to the shortest preset that covers it, and keeps the other parameters", async () => {
      const user = userEvent.setup()
      renderPicker("?from=2026-12-16T08:00:00Z&to=2026-12-16T13:00:00Z&tab=activity")
      await open(user)
      await user.click(screen.getByRole("button", { name: /Back to live/ }))
      expect(where()).toBe("/?tab=activity&range=6h")
    })

    it("adds a history entry, so Back returns to the window", async () => {
      const user = userEvent.setup()
      renderPicker("?from=2026-12-16T08:00:00Z&to=2026-12-16T13:00:00Z")
      await open(user)
      await user.click(screen.getByRole("button", { name: /Back to live/ }))
      expect(params().get("range")).toBe("6h")
      await user.click(screen.getByRole("button", { name: "Go back" }))
      expect(params().get("from")).toBe("2026-12-16T08:00:00Z")
    })
  })
})

describe("a window in the past", () => {
  function Poll({ fetcher }: { fetcher: () => Promise<number> }) {
    const { range } = useTimeRange()
    useQuery({
      queryKey: ["poll", range.value],
      queryFn: fetcher,
      refetchInterval: pollEvery(range, 30_000),
      staleTime: 0,
    })
    return null
  }

  const polls = async (search: string) => {
    vi.useFakeTimers({ shouldAdvanceTime: false })
    const fetcher = vi.fn(() => Promise.resolve(1))
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[`/${search}`]}>
          <Poll fetcher={fetcher} />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(0)
    })
    const first = fetcher.mock.calls.length
    await act(async () => {
      await vi.advanceTimersByTimeAsync(95_000)
    })
    return fetcher.mock.calls.length - first
  }

  it("is polled for a preset", async () => {
    expect(await polls("?range=1h")).toBeGreaterThanOrEqual(2)
  })

  it("is not polled once its window ended a while ago", async () => {
    expect(await polls("?from=2026-12-16T08:00:00Z&to=2026-12-16T09:00:00Z")).toBe(0)
  })

  it("is polled while its window still ends about now", () => {
    const now = new Date()
    const range = parseTimeRange(new URLSearchParams(windowSearch("", new Date(now.getTime() - 600_000), now)))
    expect(pollEvery(range, 1000)).toBe(1000)
  })
})

describe("the connection pill", () => {
  const pill = (search: string, path = "/") => {
    const client = new QueryClient()
    client.setQueryData(["probe"], 1)
    render(
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[`${path}${search}`]}>
          <ConnectionPill />
        </MemoryRouter>
      </QueryClientProvider>,
    )
  }

  it("says Live on a preset", () => {
    pill("?range=1h")
    expect(screen.getByTitle(/^Live/)).toBeTruthy()
  })

  it("says Fixed window, not Live, on a window in the past", () => {
    pill("?from=2026-12-16T08:00:00Z&to=2026-12-16T09:00:00Z")
    expect(screen.queryByTitle(/^Live/)).toBeNull()
    expect(screen.getByTitle("Fixed window")).toBeTruthy()
  })

  it("is a bare dot where its words are hidden: the frame shows from the width its words do", () => {
    pill("?range=1h")
    const frame = screen.getByTitle(/^Live/).firstElementChild as HTMLElement
    const drawsFrame = frame.className.split(" ").filter((c) => /^(rounded|border|px-|py-)/.test(c.replace(/^\w+:/, "")))
    expect(drawsFrame.length).toBeGreaterThan(0)
    expect(drawsFrame.filter((c) => !c.startsWith("xl:"))).toEqual([])
    expect(screen.getByText(/^Live/).className).toContain("xl:not-sr-only")
  })

  it("keeps its frame and words down to phone width in an outage, and says where the data is from", () => {
    onlineManager.setOnline(false)
    try {
      pill("?range=1h")
      const words = screen.getByText(/^Reconnecting · data from /)
      expect(words.className).toContain("sm:not-sr-only")
      expect(words.className).not.toContain("xl:")
      const frame = screen.getByTitle(/^Reconnecting/).firstElementChild as HTMLElement
      const drawsFrame = frame.className.split(" ").filter((c) => /^(rounded|border|px-|py-)/.test(c.replace(/^\w+:/, "")))
      expect(drawsFrame.length).toBeGreaterThan(0)
      expect(drawsFrame.filter((c) => !c.startsWith("sm:"))).toEqual([])
      expect(screen.queryByTitle(/^Live/)).toBeNull()
    } finally {
      onlineManager.setOnline(true)
    }
  })

  it("stays live on a page with no time range, whatever the address says", () => {
    pill("?from=2026-12-16T08:00:00Z&to=2026-12-16T09:00:00Z", "/settings/users")
    expect(screen.getByTitle(/^Live/)).toBeTruthy()
  })
})
