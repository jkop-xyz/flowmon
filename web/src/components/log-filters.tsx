import { Search, X } from "lucide-react"
import { useState, type FormEvent } from "react"

import { FilterSheet } from "@/components/filter-sheet"
import { Field } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { facetsOf, flowmonSource, severityNames, type Dimension, type Grouping, type LogFacets, type LogView, groupings } from "@/lib/logs"
import { formatNumber } from "@/lib/format"
import { NamePending } from "@/components/named"
import { sourceName } from "@/lib/names"
import { useSources } from "@/lib/sources"
import { SM, useMinWidth } from "@/hooks/use-min-width"

const ANY = "any"

const defaultMenus: { dim: Dimension; label: string }[] = [
  { dim: "source", label: "Data Source" },
  { dim: "host", label: "Host" },
  { dim: "app", label: "App" },
  { dim: "unit", label: "Unit" },
  { dim: "container", label: "Container" },
]

type SearchMode = "text" | "regex"

/** Text and regex search, applied together when submitted. */
function SearchBox({ view, onChange }: { view: LogView; onChange: (v: LogView) => void }) {
  const [mode, setMode] = useState<SearchMode>(view.regex ? "regex" : "text")
  const [draft, setDraft] = useState(view.regex || view.q)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    onChange({ ...view, q: mode === "text" ? draft : "", regex: mode === "regex" ? draft : "" })
  }
  return (
    <form noValidate onSubmit={submit} className="flex min-w-[15rem] flex-1 gap-2" role="search">
      <Select value={mode} onValueChange={(v) => setMode(v as SearchMode)}>
        <SelectTrigger size="sm" aria-label="Search mode" className="w-[5.5rem] shrink-0">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="text">Text</SelectItem>
          <SelectItem value="regex">Regex</SelectItem>
        </SelectContent>
      </Select>
      <Input
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        aria-label={mode === "text" ? "Search message text" : "Search message by regex"}
        placeholder={mode === "text" ? "Search messages" : "Regular expression (RE2)"}
        title={mode === "text" ? "Messages containing this text, ignoring case" : "Messages matching this RE2 expression. Searches at most the newest 24 hours. Start with (?i) to ignore case."}
        className={mode === "regex" ? "h-8 font-mono" : "h-8"}
      />
      <Button type="submit" size="sm">
        <Search />
        <span className="sr-only sm:not-sr-only">Search</span>
      </Button>
    </form>
  )
}

/** The Logs page's filters: search, minimum severity, a menu for each facet, grouping and Live tail. */
export function LogFilters({
  view,
  facets,
  tailOn,
  onTail,
  onChange,
  hide = [],
  labels = {},
  ownLines,
}: {
  /** Offers a switch for Flowmon's own lines, which are hidden by default. */
  ownLines?: boolean
  /** Dimensions with no menu, and no grouping. */
  hide?: Dimension[]
  /** Another name for a dimension's menu. */
  labels?: Partial<Record<Dimension, string>>
  view: LogView
  facets: LogFacets | undefined
  tailOn: boolean
  onTail: (on: boolean) => void
  onChange: (v: LogView) => void
}) {
  const sources = useSources()
  const wide = useMinWidth(SM)
  const [sheetOpen, setSheetOpen] = useState(false)
  const menuDims = defaultMenus.filter(({ dim }) => !hide.includes(dim))
  const set = [view.severity, ...menuDims.map(({ dim }) => view[dim]), view.group].filter(Boolean).length
  // Every source the menu lists, so Data Sources that are gone can be told apart without their IDs.
  const sourceIds = [...facetsOf(facets, "source").map((f) => f.value), view.source].filter(Boolean)
  const menus = (
    <div className="grid grid-cols-2 gap-3 md:grid-cols-4 xl:grid-cols-[repeat(7,minmax(0,1fr))]">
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
      {menuDims.map(({ dim, label: defaultLabel }) => {
        const label = labels[dim] ?? defaultLabel
        const list = facetsOf(facets, dim)
        const current = view[dim]
        const shown = current && !list.some((f) => f.value === current) ? [...list, { value: current, count: 0 }] : list
        return (
          <Field key={dim} id={`f-${dim}`} label={label}>
            <Select value={current || ANY} onValueChange={(v) => onChange({ ...view, [dim]: v === ANY ? "" : v })}>
              <SelectTrigger id={`f-${dim}`} size="sm" className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={ANY}>Any</SelectItem>
                {shown
                  .filter((f) => f.value !== "")
                  .map((f) => (
                    <SelectItem key={f.value} value={f.value}>
                      {dim === "source" ? (
                        sources.isPending ? <NamePending what="Loading" /> : sourceName(f.value, sources.data, sourceIds).text
                      ) : (
                        f.value
                      )}
                      {f.count > 0 && <span className="text-muted-foreground tabular-nums"> · {formatNumber(f.count)}</span>}
                    </SelectItem>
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
        <SearchBox key={`${view.q}|${view.regex}`} view={view} onChange={onChange} />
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
            <Switch checked={view.own || view.source === flowmonSource} disabled={view.source === flowmonSource} onCheckedChange={(on) => onChange({ ...view, own: on })} aria-label="Flowmon's own lines" />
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
