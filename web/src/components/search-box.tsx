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
  fetchSearch,
  flatResults,
  iconOfKind,
  keepRange,
  loadRecents,
  moveIndex,
  opensSearch,
  rememberRecent,
  type SearchGroup,
  type SearchResult,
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
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented) return
      const target = e.target as Element | null
      if (!opensSearch({ key: e.key, metaKey: e.metaKey, ctrlKey: e.ctrlKey, altKey: e.altKey, shiftKey: e.shiftKey, target })) return
      e.preventDefault()
      setOpen(true)
    }
    document.addEventListener("keydown", onKey)
    return () => document.removeEventListener("keydown", onKey)
  }, [])

  return (
    <>
      <button
        type="button"
        onClick={() => setOpen(true)}
        className="hidden h-8 w-full max-w-72 items-center gap-2 rounded-lg border border-input bg-transparent px-2.5 text-sm text-muted-foreground transition-colors outline-none hover:bg-muted focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 sm:flex dark:bg-input/30"
      >
        <SearchIcon className="size-4 shrink-0" aria-hidden />
        <span className="flex-1 truncate text-left">{placeholder}</span>
        <Kbd aria-hidden>{shortcutHint()}</Kbd>
        <span className="sr-only">Search</span>
      </button>
      <Button type="button" variant="ghost" size="icon" className="sm:hidden" aria-label="Search" onClick={() => setOpen(true)}>
        <SearchIcon />
      </Button>
      {open && <SearchDialog onClose={() => setOpen(false)} />}
    </>
  )
}

function SearchDialog({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate()
  const { search: currentSearch } = useLocation()
  const session = useSession()
  const username = session?.username ?? ""
  const permissions = useMemo(() => session?.permissions ?? [], [session])
  const [text, setText] = useState("")
  const [active, setActive] = useState(0)
  const [recents, setRecents] = useState(() => loadRecents(browserStorage(), username))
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
  // What the server found is for the text it was asked about; the browser's own results follow the field at once.
  const groups = useMemo<SearchGroup[]>(() => {
    if (!query) return []
    return [...(debounced === query || found.isPlaceholderData ? (found.data?.groups ?? []) : []), ...extraGroups(query, permissions)]
  }, [query, debounced, found.data, found.isPlaceholderData, permissions])
  const results = useMemo(() => flatResults(groups), [groups])
  const showingRecents = query === ""
  const rows = showingRecents ? recents.length : results.length

  // The first row is active again whenever the results change.
  const resetKey = `${query}|${found.data?.query}`
  const [seenKey, setSeenKey] = useState(resetKey)
  if (seenKey !== resetKey) {
    setSeenKey(resetKey)
    setActive(0)
  }
  useEffect(() => {
    listRef.current?.querySelector('[data-active="true"]')?.scrollIntoView({ block: "nearest" })
  }, [active, groups])

  const open = (r: SearchResult) => {
    setRecents(rememberRecent(browserStorage(), username, query))
    onClose()
    navigate(keepRange(r.path, currentSearch))
  }
  const choose = (i: number) => {
    if (showingRecents) {
      if (recents[i] !== undefined) setText(recents[i])
    } else if (results[i]) open(results[i])
  }

  const onKeyDown = (e: React.KeyboardEvent) => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      e.preventDefault()
      setActive((a) => moveIndex(a, e.key === "ArrowDown" ? 1 : -1, rows))
    } else if (e.key === "Enter" && !e.nativeEvent.isComposing) {
      e.preventDefault()
      choose(active)
    }
  }

  const pending = query !== "" && (found.isFetching || debounced !== query)
  const nothing = query !== "" && !pending && results.length === 0
  const activeId = rows > 0 && active >= 0 ? `${listId}-${active}` : undefined

  let index = -1
  return (
    <CommandDialog open onOpenChange={(o) => !o && onClose()} title="Search" description="Search for an IP address, a MAC address or a name. Use the arrow keys to move and Enter to open.">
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
        aria-expanded={rows > 0}
        aria-controls={listId}
        aria-activedescendant={activeId}
        autoFocus
      />
      <CommandList id={listId} ref={listRef} aria-label="Results">
        {found.isError && query !== "" && <CommandEmpty>The search failed: {found.error.message}</CommandEmpty>}
        {showingRecents &&
          (recents.length > 0 ? (
            <CommandGroup heading="Recent searches" id={`${listId}-recent`}>
              {recents.map((r, i) => (
                <CommandItem key={r} id={`${listId}-${i}`} active={i === active} onMouseMove={() => setActive(i)} onClick={() => choose(i)}>
                  {(() => {
                    const Icon = iconOfKind("recent")
                    return <Icon className="size-4 text-muted-foreground" aria-hidden />
                  })()}
                  <span className="truncate font-mono text-ident">{r}</span>
                </CommandItem>
              ))}
            </CommandGroup>
          ) : (
            <CommandEmpty>Type an IP address, a MAC address, a network such as 192.168.88.0/24, or a name.</CommandEmpty>
          ))}
        {groups.map((g) => (
          <CommandGroup key={g.kind} heading={g.label} id={`${listId}-${g.kind}`}>
            {g.results.map((r) => {
              const i = ++index
              const Icon = iconOfKind(g.kind)
              return (
                <CommandItem key={r.path + r.title} id={`${listId}-${i}`} active={i === active} onMouseMove={() => setActive(i)} onClick={() => open(r)}>
                  <Icon className="size-4 text-muted-foreground" aria-hidden />
                  <span className="min-w-0 flex-1">
                    <span className="block truncate font-medium">{r.title}</span>
                    {r.detail && <span className="block truncate text-xs text-muted-foreground">{r.detail}</span>}
                  </span>
                  {i === active && <ArrowRight className="size-4 text-muted-foreground" aria-hidden />}
                </CommandItem>
              )
            })}
            {g.more && (
              <CommandItem
                id={`${listId}-more-${g.kind}`}
                active={false}
                className="text-muted-foreground"
                onClick={() => {
                  onClose()
                  navigate(keepRange(g.more!.path, currentSearch))
                }}
              >
                <span className="px-7 text-xs">{g.more.label}</span>
              </CommandItem>
            )}
          </CommandGroup>
        ))}
        {nothing && <CommandEmpty>Nothing matches “{query}”.</CommandEmpty>}
        {pending && results.length === 0 && <CommandEmpty>Searching…</CommandEmpty>}
      </CommandList>
      <div className="sr-only" role="status" aria-live="polite">
        {query === "" ? "" : pending ? "Searching" : `${results.length} results`}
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
