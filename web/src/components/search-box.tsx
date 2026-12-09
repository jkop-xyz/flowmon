import { useQuery } from "@tanstack/react-query"
import { ArrowRight, SearchIcon, XIcon } from "lucide-react"
import { useEffect, useId, useMemo, useRef, useState } from "react"
import { Dialog as DialogPrimitive } from "radix-ui"
import { useLocation, useNavigate } from "react-router"

import { Button } from "@/components/ui/button"
import { CommandDialog, CommandEmpty, CommandFooter, CommandGroup, CommandInput, CommandItem, CommandList, Kbd } from "@/components/ui/command"
import { useSession } from "@/hooks/use-can"
import {
  browserStorage,
  extraGroups,
  enterAction,
  fetchSearch,
  flatRows,
  iconOfKind,
  keepRange,
  loadRecents,
  moveIndex,
  opensSearch,
  rememberRecent,
  restoreFocus,
  searchView,
  type SearchRow,
} from "@/lib/search"

const placeholder = "Search IP, MAC or name…"

/** The shortcut hint: ⌘K on a Mac, Ctrl K elsewhere. */
function shortcutHint(): string {
  try {
    return /Mac|iPhone|iPad/.test(navigator.platform) ? "⌘K" : "Ctrl K"
  } catch {
    return "Ctrl K"
  }
}

/** A value that follows `value` after it has held still for `ms`. */
function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

/**
 * The top bar's search: a field on wide screens, a magnifier on phones, and the
 * ⌘K / Ctrl+K and "/" shortcuts. It opens the search dialog.
 */
export function SearchBox() {
  const [open, setOpen] = useState(false)
  // The dialog has no Trigger, so Radix can't know what to give focus back to.
  const opener = useRef<HTMLElement | null>(null)
  const show = () => {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    setOpen(true)
  }
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return
      const target = e.target as Element | null
      if (!opensSearch({ key: e.key, metaKey: e.metaKey, ctrlKey: e.ctrlKey, altKey: e.altKey, shiftKey: e.shiftKey, target })) return
      e.preventDefault()
      show()
    }
    document.addEventListener("keydown", onKey)
    return () => document.removeEventListener("keydown", onKey)
  }, [])

  return (
    <>
      <button
        type="button"
        onClick={show}
        className="hidden h-8 w-full max-w-72 items-center gap-2 rounded-lg border border-input bg-transparent px-2.5 text-sm text-muted-foreground transition-colors outline-none hover:bg-muted focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 sm:flex dark:bg-input/30"
      >
        <SearchIcon className="size-4 shrink-0" aria-hidden />
        <span className="flex-1 truncate text-left">{placeholder}</span>
        <Kbd aria-hidden>{shortcutHint()}</Kbd>
        <span className="sr-only">Search</span>
      </button>
      <Button type="button" variant="ghost" size="icon" className="sm:hidden" aria-label="Search" onClick={show}>
        <SearchIcon />
      </Button>
      {open && <SearchDialog onClose={() => setOpen(false)} onCloseAutoFocus={(e) => { e.preventDefault(); restoreFocus(opener.current) }} />}
    </>
  )
}

function SearchDialog({ onClose, onCloseAutoFocus }: { onClose: () => void; onCloseAutoFocus: (e: Event) => void }) {
  const navigate = useNavigate()
  const { search: currentSearch } = useLocation()
  const session = useSession()
  const username = session?.username ?? ""
  const permissions = useMemo(() => session?.permissions ?? [], [session])
  const [text, setText] = useState("")
  const [active, setActive] = useState(0)
  const [recents] = useState(() => loadRecents(browserStorage(), username))
  const listId = useId()
  const listRef = useRef<HTMLDivElement>(null)

  const query = text.trim()
  const debounced = useDebounced(query, 120)
  const found = useQuery({
    queryKey: ["search", debounced],
    queryFn: ({ signal }) => fetchSearch(debounced, signal),
    enabled: debounced !== "",
    staleTime: 10_000,
    placeholderData: (previous) => previous,
  })
  const extras = useMemo(() => extraGroups(query, permissions), [query, permissions])
  const { ready, groups } = useMemo(() => searchView(query, found.data, extras), [query, found.data, extras])
  const rows = useMemo(() => flatRows(groups), [groups])
  const showingRecents = query === ""
  const count = showingRecents ? recents.length : rows.length

  // The first row is active again whenever the rows change.
  const resetKey = `${query}|${ready}`
  const [seenKey, setSeenKey] = useState(resetKey)
  if (seenKey !== resetKey) {
    setSeenKey(resetKey)
    setActive(0)
  }
  useEffect(() => {
    listRef.current?.querySelector('[data-active="true"]')?.scrollIntoView({ block: "nearest" })
  }, [active, groups])

  const open = (r: SearchRow) => {
    // The dialog closes, so the list it shows needn't follow.
    if (!r.more) rememberRecent(browserStorage(), username, query)
    onClose()
    navigate(keepRange(r.path, currentSearch))
  }
  // Enter before the server has answered for this text waits for the answer, then opens its first row.
  const queued = useRef("")
  useEffect(() => {
    if (queued.current !== query || !ready) return
    queued.current = ""
    const action = enterAction(ready, rows, 0)
    if (action.do === "open") open(action.row)
  })
  const choose = (i: number) => {
    if (showingRecents) {
      if (recents[i] !== undefined) setText(recents[i])
      return
    }
    const action = enterAction(ready, rows, i)
    if (action.do === "open") open(action.row)
    else if (action.do === "wait") queued.current = query
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault()
      setActive((a) => moveIndex(a, e.key === "ArrowDown" ? 1 : -1, count))
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault()
      choose(active)
    }
  }

  const pending = query !== "" && !ready && !found.isError
  const nothing = query !== "" && ready && rows.length === 0
  const activeId = count > 0 && active >= 0 ? `${listId}-${active}` : undefined

  const message = found.isError && query !== "" ? `The search failed: ${found.error.message}` : nothing ? `Nothing matches “${query}”.` : pending && rows.length === 0 ? "Searching…" : showingRecents && recents.length === 0 ? "Type an IP address, a MAC address, a network such as 192.168.88.0/24, or a name." : ""

  let index = -1
  return (
    <CommandDialog
      open
      onOpenChange={(o) => !o && onClose()}
      onCloseAutoFocus={onCloseAutoFocus}
      title="Search"
      description="Search for an IP address, a MAC address or a name. Use the arrow keys to move and Enter to open."
    >
      <DialogPrimitive.Close asChild>
        <Button type="button" variant="ghost" size="icon-sm" className="absolute top-2.5 right-2.5 sm:hidden" aria-label="Close search">
          <XIcon />
        </Button>
      </DialogPrimitive.Close>
      <CommandInput
        value={text}
        onChange={(e) => setText(e.target.value)}
        onKeyDown={onKeyDown}
        placeholder={placeholder}
        aria-label="Search IP, MAC or name"
        aria-expanded={count > 0}
        aria-controls={listId}
        aria-activedescendant={activeId}
        autoFocus
      />
      {message && <CommandEmpty>{message}</CommandEmpty>}
      <CommandList id={listId} ref={listRef} aria-label="Results" className={count === 0 ? "hidden" : undefined}>
        {showingRecents && recents.length > 0 && (
          <CommandGroup heading="Recent searches" id={`${listId}-recent`}>
            {recents.map((r, i) => {
              const Icon = iconOfKind("recent")
              return (
                <CommandItem key={r} id={`${listId}-${i}`} active={i === active} onMouseMove={() => setActive(i)} onClick={() => choose(i)}>
                  <Icon className="size-4 text-muted-foreground" aria-hidden />
                  <span className="truncate font-mono text-ident">{r}</span>
                </CommandItem>
              )
            })}
          </CommandGroup>
        )}
        {groups.map((g) => (
          <CommandGroup key={g.kind} heading={g.label} id={`${listId}-${g.kind}`}>
            {[...g.results.map((r) => ({ ...r, kind: g.kind, more: false })), ...(g.more ? [{ title: g.more.label, path: g.more.path, kind: g.kind, more: true }] : [])].map((r) => {
              const i = ++index
              const Icon = iconOfKind(g.kind)
              return (
                <CommandItem
                  key={r.path + r.title}
                  id={`${listId}-${i}`}
                  active={i === active}
                  className={r.more ? "text-muted-foreground" : undefined}
                  onMouseMove={() => setActive(i)}
                  onClick={() => open(r)}
                >
                  {r.more ? (
                    <span className="px-7 text-xs">{r.title}</span>
                  ) : (
                    <>
                      <Icon className="size-4 text-muted-foreground" aria-hidden />
                      <span className="min-w-0 flex-1">
                        <span className="block truncate font-medium">{r.title}</span>
                        {r.detail && <span className="block truncate text-xs text-muted-foreground">{r.detail}</span>}
                      </span>
                      {i === active && <ArrowRight className="size-4 text-muted-foreground" aria-hidden />}
                    </>
                  )}
                </CommandItem>
              )
            })}
          </CommandGroup>
        ))}
      </CommandList>
      <div className="sr-only" role="status" aria-live="polite">
        {query === "" ? "" : pending ? "Searching" : `${rows.length} results`}
      </div>
      <CommandFooter>
        <span>
          <Kbd>↑</Kbd> <Kbd>↓</Kbd> move
        </span>
        <span>
          <Kbd>↵</Kbd> open
        </span>
        <span>
          <Kbd>esc</Kbd> close
        </span>
      </CommandFooter>
    </CommandDialog>
  )
}
