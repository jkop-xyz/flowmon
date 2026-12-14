import { describe, expect, it } from "vitest"

import type { Permission } from "@/lib/auth"
import {
  extraGroups,
  extraResultKinds,
  enterAction,
  flatRows,
  forgetRecents,
  restoreFocus,
  searchView,
  type SearchResponse,
  inTextField,
  keepRange,
  loadRecents,
  moveIndex,
  opensSearch,
  rememberRecent,
  withRecent,
  type KeyLike,
  type KeyValueStore,
} from "@/lib/search"

const viewer: Permission[] = ["read", "preferences:write"]
const operator: Permission[] = ["read", "preferences:write", "logs:read"]

describe("extra results", () => {
  it("offers Search logs only to users who can read logs", () => {
    expect(extraGroups("192.0.2.9", viewer)).toEqual([])
    const groups = extraGroups("192.0.2.9", operator)
    expect(groups).toHaveLength(1)
    expect(groups[0].results[0]).toMatchObject({ title: "Search logs for “192.0.2.9”", path: "/logs?q=192.0.2.9" })
  })

  it("puts the text in the Logs page's own q parameter, escaped", () => {
    expect(extraGroups("auth failed & more", operator)[0].results[0].path).toBe("/logs?q=auth+failed+%26+more")
  })

  it("offers nothing for an empty query", () => {
    expect(extraGroups("   ", operator)).toEqual([])
  })

  it("takes a new kind from one entry", () => {
    const kinds = [...extraResultKinds, { kind: "x", label: "X", permission: "system:logs" as Permission, build: (q: string) => ({ title: q, path: "/x" }) }]
    expect(extraGroups("a", operator, kinds).map((g) => g.kind)).toEqual(["logs"])
    expect(extraGroups("a", [...operator, "system:logs"], kinds).map((g) => g.kind)).toEqual(["logs", "x"])
  })
})

describe("walking the results", () => {
  it("flattens groups in order, each Show all row after its group's results", () => {
    const g = (kind: string, ...paths: string[]) => ({ kind, label: kind, results: paths.map((path) => ({ title: path, path })) })
    const more = { ...g("a", "/1", "/2"), more: { label: "Show all", path: "/all" } }
    const rows = flatRows([more, g("b", "/3")])
    expect(rows.map((r) => r.path)).toEqual(["/1", "/2", "/all", "/3"])
    expect(rows.map((r) => !!r.more)).toEqual([false, false, true, false])
  })

  it("wraps at both ends and starts from the right end", () => {
    expect(moveIndex(-1, 1, 3)).toBe(0)
    expect(moveIndex(-1, -1, 3)).toBe(2)
    expect(moveIndex(2, 1, 3)).toBe(0)
    expect(moveIndex(0, -1, 3)).toBe(2)
    expect(moveIndex(1, 1, 3)).toBe(2)
    expect(moveIndex(0, 1, 0)).toBe(-1)
  })
})

describe("keeping the time range", () => {
  it("carries the range of the page, not the Exporter", () => {
    expect(keepRange("/devices/02:00:5e:00:00:01", "?range=7d&exporter=192.168.88.1")).toBe("/devices/02:00:5e:00:00:01?range=7d")
    expect(keepRange("/hosts/192.168.88.20", "?from=2026-12-01T00:00:00Z&to=2026-12-02T00:00:00Z")).toBe(
      "/hosts/192.168.88.20?from=2026-12-01T00%3A00%3A00Z&to=2026-12-02T00%3A00%3A00Z",
    )
  })

  it("keeps a path's own query and hash", () => {
    expect(keepRange("/sources?adguard=d1#kind-adguard", "?range=7d")).toBe("/sources?adguard=d1&range=7d#kind-adguard")
    expect(keepRange("/logs?q=a", "?range=7d")).toBe("/logs?q=a&range=7d")
  })

  it("leaves a path that names its own range", () => {
    expect(keepRange("/hosts/192.168.88.20?range=1h", "?range=7d")).toBe("/hosts/192.168.88.20?range=1h")
  })

  it("adds nothing when the page has no range", () => {
    expect(keepRange("/remote/2001:db8::1", "")).toBe("/remote/2001:db8::1")
    expect(keepRange("/sources#exporters", "?exporter=192.168.88.1")).toBe("/sources#exporters")
  })
})

const key = (k: string, extra: Partial<KeyLike> = {}): KeyLike => ({
  key: k,
  metaKey: false,
  ctrlKey: false,
  altKey: false,
  shiftKey: false,
  target: { tagName: "BODY" },
  ...extra,
})

describe("opening the search", () => {
  it("opens on ⌘K and Ctrl+K, even from a text field", () => {
    expect(opensSearch(key("k", { metaKey: true }))).toBe(true)
    expect(opensSearch(key("K", { ctrlKey: true }))).toBe(true)
    expect(opensSearch(key("k", { ctrlKey: true, target: { tagName: "INPUT" } }))).toBe(true)
  })

  it("opens on / outside text fields only", () => {
    expect(opensSearch(key("/"))).toBe(true)
    expect(opensSearch(key("/", { target: { tagName: "INPUT" } }))).toBe(false)
    expect(opensSearch(key("/", { target: { tagName: "TEXTAREA" } }))).toBe(false)
    expect(opensSearch(key("/", { target: { tagName: "DIV", isContentEditable: true } }))).toBe(false)
    expect(opensSearch(key("/", { target: { tagName: "DIV", getAttribute: () => "textbox" } }))).toBe(false)
    expect(opensSearch(key("/", { target: null }))).toBe(true)
  })

  it("ignores other keys and chords", () => {
    expect(opensSearch(key("k"))).toBe(false)
    expect(opensSearch(key("k", { metaKey: true, shiftKey: true }))).toBe(false)
    expect(opensSearch(key("k", { metaKey: true, altKey: true }))).toBe(false)
    expect(opensSearch(key("/", { ctrlKey: true }))).toBe(false)
    expect(inTextField({ tagName: "button" })).toBe(false)
  })
})

function memory(initial: Record<string, string> = {}): KeyValueStore & { data: Record<string, string> } {
  const data = { ...initial }
  return { data, getItem: (k) => data[k] ?? null, setItem: (k, v) => void (data[k] = v), removeItem: (k) => void delete data[k] }
}

describe("recent searches", () => {
  it("puts the newest first, once, and keeps a few", () => {
    expect(withRecent(["b", "a"], "A")).toEqual(["A", "b"])
    expect(withRecent(["b", "a"], "  ")).toEqual(["b", "a"])
    const many = withRecent(["6", "5", "4", "3", "2", "1"], "7")
    expect(many).toEqual(["7", "6", "5", "4", "3", "2"])
  })

  it("keeps each user's list apart", () => {
    const store = memory()
    rememberRecent(store, "ada", "192.168.88.20")
    rememberRecent(store, "bob", "kitchen")
    rememberRecent(store, "ada", "02:00:5e:00:00:01")
    expect(loadRecents(store, "ada")).toEqual(["02:00:5e:00:00:01", "192.168.88.20"])
    expect(loadRecents(store, "bob")).toEqual(["kitchen"])
  })

  it("works without storage, and with storage that throws or holds rubbish", () => {
    expect(rememberRecent(null, "ada", "kitchen")).toEqual(["kitchen"])
    expect(loadRecents(null, "ada")).toEqual([])
    const broken: KeyValueStore = {
      getItem: () => {
        throw new Error("blocked")
      },
      setItem: () => {
        throw new Error("full")
      },
      removeItem: () => {},
    }
    expect(rememberRecent(broken, "ada", "kitchen")).toEqual(["kitchen"])
    for (const rubbish of ["{", "42", '{"a":1}', '[1,"ok",""]']) {
      expect(loadRecents(memory({ "flowmon.search.recent.ada": rubbish }), "ada")).toEqual(rubbish === '[1,"ok",""]' ? ["ok"] : [])
    }
  })
})

const response = (query: string, ...paths: string[]): SearchResponse => ({
  query,
  kind: "text",
  groups: [{ kind: "device", label: "Devices", results: paths.map((path) => ({ title: path, path })) }],
})
const logsRow = extraGroups("kitchen", operator)

describe("results for the text in the field", () => {
  it("uses the server's groups only when they answer this text", () => {
    expect(searchView("kitchen", response("kitchen", "/devices/a"), logsRow).groups.map((g) => g.kind)).toEqual(["device", "logs"])
    // The answer for the text before the last keystroke is kept while the new one loads: not shown.
    const stale = searchView("kitchen sink", response("kitchen", "/devices/a"), extraGroups("kitchen sink", operator))
    expect(stale.ready).toBe(false)
    expect(stale.groups.map((g) => g.kind)).toEqual(["logs"])
    expect(searchView("kitchen", undefined, logsRow)).toMatchObject({ ready: false })
  })

  it("makes Enter wait for the answer rather than open the Search logs row", () => {
    const pending = searchView("kitchen", undefined, logsRow)
    expect(enterAction(pending.ready, flatRows(pending.groups), 0)).toEqual({ do: "wait" })
    const stale = searchView("kitchen sink", response("kitchen", "/devices/a"), extraGroups("kitchen sink", operator))
    expect(enterAction(stale.ready, flatRows(stale.groups), 0)).toEqual({ do: "wait" })
  })

  it("opens the highlighted row of the answer, or its first, once it has arrived", () => {
    const view = searchView("kitchen", response("kitchen", "/devices/a", "/devices/b"), logsRow)
    const rows = flatRows(view.groups)
    expect(enterAction(view.ready, rows, 1)).toMatchObject({ do: "open", row: { path: "/devices/b" } })
    expect(enterAction(view.ready, rows, 9)).toMatchObject({ do: "open", row: { path: "/devices/a" } })
    // Nothing found and nothing of the browser's: nothing to open.
    expect(enterAction(true, [], 0)).toEqual({ do: "nothing" })
    // Nothing found by the server: the browser's own Search logs row is a real answer.
    const none = searchView("kitchen", response("kitchen"), logsRow)
    expect(enterAction(none.ready, flatRows(none.groups), 0)).toMatchObject({ do: "open", row: { kind: "logs" } })
  })
})

describe("focus after the dialog closes", () => {
  it("goes back to what had it, if it is still on the page", () => {
    const calls: string[] = []
    restoreFocus({ isConnected: true, focus: () => calls.push("focus") })
    restoreFocus({ isConnected: false, focus: () => calls.push("gone") })
    restoreFocus(null)
    expect(calls).toEqual(["focus"])
  })
})

describe("signing out", () => {
  it("forgets that user's recent searches only", () => {
    const store = memory()
    const withRemove = { ...store, removeItem: (k: string) => void delete store.data[k] }
    rememberRecent(withRemove, "ada", "kitchen")
    rememberRecent(withRemove, "bob", "garage")
    forgetRecents(withRemove, "ada")
    expect(loadRecents(withRemove, "ada")).toEqual([])
    expect(loadRecents(withRemove, "bob")).toEqual(["garage"])
    expect(() => forgetRecents(null, "ada")).not.toThrow()
    expect(() => forgetRecents({ ...withRemove, removeItem: () => { throw new Error("blocked") } }, "bob")).not.toThrow()
  })
})
