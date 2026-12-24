import { Search, X } from "lucide-react"
import { useState, type FormEvent } from "react"

import { FilterSheet } from "@/components/filter-sheet"
import { Field } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { facetsOf, flowmonSource, severityNames, type Dimension, type Grouping, type LogFacets, type LogLine, type LogView, groupings } from "@/lib/logs"
import { formatNumber } from "@/lib/format"
import { NamePending } from "@/components/named"
import { sourceName } from "@/lib/names"
import { useSources } from "@/lib/sources"
import { SM, useMinWidth } from "@/hooks/use-min-width"

const ANY = "any"

/** Each menu and the dimensions it lists. One with two, like the table's column, sets one of them at a time. */
const defaultMenus: { id: string; dims: { dim: Dimension; label: string; heading?: string }[] }[] = [
  { id: "source", dims: [{ dim: "source", label: "Data Source" }] },
  { id: "host", dims: [{ dim: "host", label: "Host" }] },
  {
    id: "origin",
    dims: [
      { dim: "app", label: "App", heading: "Apps" },
      { dim: "unit", label: "Unit", heading: "Units" },
    ],
  },
  { id: "container", dims: [{ dim: "container", label: "Container" }] },
]

/** What the search box searches, each a filter of the view; one at a time. */
type SearchMode = "anywhere" | "q" | "regex"

const searchModes: Record<SearchMode, { name: string; label: string; placeholder: string; title: string }> = {
  anywhere: {
    name: "Everything",
    label: "Search messages and fields",
    placeholder: "Search messages and fields",
    title: "Lines with this text in the message, the host, app, unit, container or sender, or the value of any field, ignoring case",
  },
  q: { name: "Message", label: "Search message text", placeholder: "Search messages", title: "Messages containing this text, ignoring case" },
  regex: {
    name: "Regex",
    label: "Search message by regex",
    placeholder: "Regular expression (RE2)",
    title: "Messages matching this RE2 expression. Searches at most the newest 24 hours. Start with (?i) to ignore case.",
  },
}

/** The search box, applied when submitted. `onSearch` is called when that changes nothing. */
function SearchBox({ view, onChange, onSearch }: { view: LogView; onChange: (v: LogView) => void; onSearch: () => void }) {
  const [mode, setMode] = useState<SearchMode>(view.regex ? "regex" : view.q ? "q" : "anywhere")
  const [draft, setDraft] = useState(view.regex || view.q || view.anywhere)
  const { label, placeholder, title } = searchModes[mode]
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const next = { anywhere: "", q: "", regex: "", [mode]: draft }
    // The same search again asks for what has arrived since.
    if (next.anywhere === view.anywhere && next.q === view.q && next.regex === view.regex) onSearch()
    else onChange({ ...view, ...next })
  }
  return (
    <form noValidate onSubmit={submit} className="flex min-w-full flex-1 gap-2 sm:min-w-[15rem]" role="search">
      <Select value={mode} onValueChange={(v) => setMode(v as SearchMode)}>
        <SelectTrigger size="sm" aria-label="Search mode" className="w-[7rem] shrink-0">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          {Object.entries(searchModes).map(([value, { name }]) => (
            <SelectItem key={value} value={value}>
              {name}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      <Input
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        aria-label={label}
        placeholder={placeholder}
        title={title}
        className={mode === "regex" ? "h-8 font-mono" : "h-8"}
      />
      <Button type="submit" size="sm">
        <Search />
        <span className="sr-only sm:not-sr-only">Search</span>
      </Button>
    </form>
  )
}

/** The Logs page's filters: search, minimum severity, menus of what the lines have, grouping and Live tail. */
export function LogFilters({
  view,
  facets,
  origins,
  onScreen,
  tailOn,
  onTail,
  onChange,
  onSearch,
  hide = [],
  labels = {},
  ownLines,
}: {
  /** Offers a switch that hides Flowmon's own lines. */
  ownLines?: boolean
  /** Dimensions with no menu, and no grouping. */
  hide?: Dimension[]
  /** Another name for a dimension's menu. */
  labels?: Partial<Record<Dimension, string>>
  view: LogView
  facets: LogFacets | undefined
  /** The same without the view's app and unit, for the menu that lists both. */
  origins: LogFacets | undefined
  /** The lines shown, whose values the menus offer too: Live tail shows lines from before the time range. */
  onScreen: LogLine[]
  tailOn: boolean
  onTail: (on: boolean) => void
  onChange: (v: LogView) => void
  /** Search was pressed with the search as it is: fetch the lines again. */
  onSearch: () => void
}) {
  const sources = useSources()
  const wide = useMinWidth(SM)
  const [sheetOpen, setSheetOpen] = useState(false)
  const shownMenus = defaultMenus.map((m) => ({ ...m, dims: m.dims.filter(({ dim }) => !hide.includes(dim)) })).filter((m) => m.dims.length > 0)
  const set = [view.severity, ...shownMenus.flatMap((m) => m.dims.map(({ dim }) => view[dim])), view.group].filter(Boolean).length
  const logKinds = sources.data?.kinds.filter((k) => k.category === "logs").map((k) => k.name) ?? []
  const logSources = sources.data?.sources.filter((s) => logKinds.includes(s.kind)).map((s) => s.id) ?? []
  // What a menu lists though no line in the time range has it: what is picked, every log Data Source however long it has
  // been quiet, Flowmon itself, whose lines may be switched off, and what the lines on screen have.
  const alwaysOf = (dim: Dimension) => [
    view[dim],
    ...(dim === "source" ? [...logSources, ownLines ? flowmonSource : ""] : []),
    ...onScreen.map((l) => l[dim] ?? ""),
  ]
  // Every source the menu lists, so Data Sources that are gone can be told apart without their IDs.
  const sourceIds = [...facetsOf(facets, "source").map((f) => f.value), ...alwaysOf("source")].filter(Boolean)
  /** What a menu lists of one dimension, most lines first, then what no line in the time range has. */
  const optionsOf = (dim: Dimension) => {
    const list = facetsOf(dim === "app" || dim === "unit" ? origins : facets, dim)
    const always = alwaysOf(dim).filter((v) => v && !list.some((f) => f.value === v))
    return [...list, ...[...new Set(always)].map((value) => ({ value, count: 0 }))].filter((f) => f.value !== "")
  }
  const menus = (
    <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
      <Field id="f-severity" label="Minimum severity">
        <Select value={view.severity || ANY} onValueChange={(v) => onChange({ ...view, severity: v === ANY ? "" : (v as LogView["severity"]) })}>
          <SelectTrigger id="f-severity" size="sm" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ANY}>Any</SelectItem>
            {severityNames.map((s) => (
              <SelectItem key={s} value={s}>
                {s}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      {shownMenus.map(({ id, dims }) => {
        const lists = dims.map((d) => ({ ...d, options: optionsOf(d.dim) })).filter((d) => d.options.length > 0)
        // A menu with nothing to pick isn't shown, once that is known. Few lines come from containers.
        if (lists.length === 0 && (facets || id === "container")) return null
        const label = dims.length > 1 ? "App or unit" : (labels[dims[0].dim] ?? dims[0].label)
        // The unit first, as in the table's column; ActiveFilters shows the app beside it.
        const picked = dims.findLast(({ dim }) => view[dim])?.dim
        const pick = (v: string) => {
          const cleared = Object.fromEntries(dims.map(({ dim }) => [dim, ""]))
          const at = v.indexOf(":")
          onChange({ ...view, ...cleared, ...(v !== ANY && { [v.slice(0, at)]: v.slice(at + 1) }) })
        }
        return (
          <Field key={id} id={`f-${id}`} label={label}>
            <Select value={picked ? `${picked}:${view[picked]}` : ANY} onValueChange={pick}>
              <SelectTrigger id={`f-${id}`} size="sm" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectGroup>
                  <SelectItem value={ANY}>Any</SelectItem>
                </SelectGroup>
                {lists.map(({ dim, heading, options }) => (
                  <SelectGroup key={dim}>
                    {heading && dims.length > 1 && <SelectLabel>{heading}</SelectLabel>}
                    {options.map((f) => (
                      <SelectItem key={f.value} value={`${dim}:${f.value}`}>
                        {/* In the closed menu a long name is cut, never the count. */}
                        <span className="flex min-w-0 flex-1">
                          <span className="truncate">
                            {dim === "source" ? (
                              sources.isPending ? <NamePending what="Loading" /> : sourceName(f.value, sources.data, sourceIds).text
                            ) : (
                              f.value
                            )}
                          </span>
                          {f.count > 0 && <span className="shrink-0 whitespace-pre text-muted-foreground tabular-nums"> · {formatNumber(f.count)}</span>}
                        </span>
                      </SelectItem>
                    ))}
                  </SelectGroup>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )
      })}
      <Field id="f-group" label="Group by">
        <Select value={view.group || ANY} disabled={tailOn} onValueChange={(v) => onChange({ ...view, group: v === ANY ? "" : (v as Grouping) })}>
          <SelectTrigger id="f-group" size="sm" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ANY}>No grouping</SelectItem>
            {groupings.filter((g) => !hide.includes(g)).map((g) => (
              <SelectItem key={g} value={g}>
                {g[0].toUpperCase() + g.slice(1)}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
    </div>
  )
  return (
    <div className="flex flex-col gap-3">
      {/* Remounts when the URL's search changes (a "filter on this" or a shared link), so the box follows. */}
      <div className="flex flex-wrap items-center gap-x-4 gap-y-3">
        <SearchBox key={`${view.anywhere}|${view.q}|${view.regex}`} view={view} onChange={onChange} onSearch={onSearch} />
        {!wide && (
          <FilterSheet set={set} description="Log lines that match every filter set here. Each applies as you pick it." open={sheetOpen} onOpenChange={setSheetOpen}>
            {menus}
          </FilterSheet>
        )}
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={tailOn} onCheckedChange={onTail} aria-label="Live tail" />
          Live tail
        </label>
        {ownLines && (
          <label className="flex items-center gap-2 text-sm">
            <Switch checked={view.own !== false || view.source === flowmonSource} disabled={view.source === flowmonSource} onCheckedChange={(on) => onChange({ ...view, own: on })} aria-label="Flowmon's own lines" />
            Flowmon's own lines
          </label>
        )}
      </div>
      {wide && menus}
    </div>
  )
}

/** The filters that menus can't show: other fields and a trace, each removable, and a way to clear them all. */
export function ActiveFilters({ view, onChange }: { view: LogView; onChange: (v: LogView) => void }) {
  const chips = [
    // The menu shows the unit when both are set.
    ...(view.app && view.unit ? [{ label: `app=${view.app}`, remove: () => onChange({ ...view, app: "" }) }] : []),
    ...view.fields.map((f) => ({ label: f, remove: () => onChange({ ...view, fields: view.fields.filter((x) => x !== f) }) })),
    ...(view.trace ? [{ label: `trace=${view.trace}`, remove: () => onChange({ ...view, trace: "" }) }] : []),
    ...(view.device ? [{ label: `device=${view.device}`, remove: () => onChange({ ...view, device: "" }) }] : []),
    ...(view.address ? [{ label: `from ${view.address}`, remove: () => onChange({ ...view, address: "" }) }] : []),
    ...(view.mention ? [{ label: `mentions ${view.mention}`, remove: () => onChange({ ...view, mention: "" }) }] : []),
  ]
  if (chips.length === 0) return null
  return (
    <div className="flex flex-wrap items-center gap-1.5 text-xs">
      <span className="text-muted-foreground">Also filtered by</span>
      {chips.map((c) => (
        <Button key={c.label} size="xs" variant="secondary" className="font-mono" onClick={c.remove} aria-label={`Remove filter ${c.label}`}>
          {c.label}
          <X />
        </Button>
      ))}
    </div>
  )
}
