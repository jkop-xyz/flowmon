import { Plus, X } from "lucide-react"
import { useQuery } from "@tanstack/react-query"
import { useState } from "react"

import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { FLOWMON_SOURCE, ruleFilterValue, ruleFilterView } from "@/lib/log-rule-filter"
import { facetsOf, fetchLogFacets, logsApi, severityNames, type Dimension, type LogView } from "@/lib/logs"
import { useSources } from "@/lib/sources"

const ANY = "any"

const menus: { dim: Dimension; label: string }[] = [
  { dim: "source", label: "Data Source" },
  { dim: "host", label: "Host" },
  { dim: "app", label: "App" },
  { dim: "unit", label: "Unit" },
  { dim: "container", label: "Container" },
]

/**
 * The filter of a log Rule, chosen with the Logs page's controls: text or regex, minimum severity,
 * and a menu for each facet, offering what the last 7 days held. A thin wrapper: the page's own
 * `LogFilters` also carries Live tail and grouping, and a search form that can't nest in this one.
 * Flowmon's own logs are never offered: a Rule can't match them.
 */
export function LogRuleFilter({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  const view = ruleFilterView(value)
  const set = (next: LogView) => onChange(ruleFilterValue(next))
  const [mode, setMode] = useState<"q" | "regex">(view.regex ? "regex" : "q")
  const [extra, setExtra] = useState("")
  const sources = useSources()
  const names = new Map((sources.data?.sources ?? []).map((s) => [s.id, s.name]))
  const facets = useQuery({
    queryKey: ["rule-form-log-facets"],
    queryFn: ({ signal }) => fetchLogFacets(logsApi, new URLSearchParams({ from: new Date(Date.now() - 7 * 24 * 3600_000).toISOString(), to: new Date().toISOString() }), signal),
    staleTime: 60_000,
  })
  const addField = () => {
    const f = extra.trim()
    if (f.indexOf("=") > 0 && !view.fields.includes(f)) set({ ...view, fields: [...view.fields, f] })
    setExtra("")
  }
  return (
    <div className="flex flex-col gap-3" id={id}>
      <div className="flex gap-2">
        <Select
          value={mode}
          onValueChange={(m) => {
            // The text stays, now as the other kind of search, so the stored filter follows the choice.
            const next = m as "q" | "regex"
            const text = view.regex || view.q
            setMode(next)
            set({ ...view, q: next === "q" ? text : "", regex: next === "regex" ? text : "" })
          }}
        >
          <SelectTrigger size="sm" aria-label="Search mode" className="w-[5.5rem] shrink-0">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="q">Text</SelectItem>
            <SelectItem value="regex">Regex</SelectItem>
          </SelectContent>
        </Select>
        <Input
          value={view.regex || view.q}
          aria-label={mode === "q" ? "Message contains" : "Message matches regex"}
          placeholder={mode === "q" ? "Message contains" : "Regular expression (RE2)"}
          className={mode === "regex" ? "h-8 font-mono" : "h-8"}
          onChange={(e) => set({ ...view, q: mode === "q" ? e.target.value : "", regex: mode === "regex" ? e.target.value : "" })}
        />
      </div>
      <div className="grid grid-cols-2 gap-3">
        <Select value={view.severity || ANY} onValueChange={(v) => set({ ...view, severity: v === ANY ? "" : (v as LogView["severity"]) })}>
          <SelectTrigger size="sm" className="w-full" aria-label="Minimum severity">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ANY}>Any severity</SelectItem>
            {severityNames.map((s) => (
              <SelectItem key={s} value={s}>
                {s} or worse
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {menus.map(({ dim, label }) => {
          const list = facetsOf(facets.data, dim).filter((f) => f.value !== "" && !(dim === "source" && f.value === FLOWMON_SOURCE))
          const current = view[dim]
          const shown = current && !list.some((f) => f.value === current) ? [...list, { value: current, count: 0 }] : list
          return (
            <Select key={dim} value={current || ANY} onValueChange={(v) => set({ ...view, [dim]: v === ANY ? "" : v })}>
              <SelectTrigger size="sm" className="w-full" aria-label={label}>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={ANY}>Any {label.toLowerCase()}</SelectItem>
                {shown.map((f) => (
                  <SelectItem key={f.value} value={f.value}>
                    {(dim === "source" && names.get(f.value)) || f.value}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )
        })}
      </div>
      <div className="flex flex-col gap-2">
        {view.fields.map((f) => (
          <Button key={f} type="button" size="xs" variant="secondary" className="justify-between font-mono" aria-label={`Remove field ${f}`} onClick={() => set({ ...view, fields: view.fields.filter((x) => x !== f) })}>
            {f}
            <X />
          </Button>
        ))}
        <div className="flex gap-2">
          <Input
            value={extra}
            aria-label="Field filter"
            placeholder="field=value, such as event=auth.failed"
            className="h-8 font-mono"
            onChange={(e) => setExtra(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault()
                addField()
              }
            }}
          />
          <Button type="button" size="sm" variant="outline" onClick={addField}>
            <Plus />
            Add
          </Button>
        </div>
      </div>
    </div>
  )
}
