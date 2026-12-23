import { useQuery } from "@tanstack/react-query"
import { ChevronLeft, ChevronRight, X } from "lucide-react"
import { useEffect, useState, type FormEvent } from "react"
import { useSearchParams } from "react-router"

import { FilterSheet } from "@/components/filter-sheet"
import { FlowGroupTable } from "@/components/flow-groups"
import { FlowDetailSheet, FlowTable } from "@/components/flow-table"
import { Field, Page, QueryError, Section, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Refreshing } from "@/components/refreshing"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { LG, SM, useMinWidth } from "@/hooks/use-min-width"
import {
  type Direction,
  type FlowFilters,
  type FlowGroup,
  type FlowGroupBy,
  type FlowPage,
  type FlowSort,
} from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { directionInfo, groupLabels } from "@/lib/flows"
import { formatDateTime, formatNumber } from "@/lib/format"
import { pageParam } from "@/lib/shared-search"
import { resolveRange, useTimeRange } from "@/lib/time-range"
import { explorerFlowsQuery, explorerGroupsQuery, exporterOptionsQuery } from "@/lib/queries"

const filterKeys = ["host", "device", "remote", "domain", "asn", "country", "protocol", "port", "direction"] as const satisfies (keyof FlowFilters)[]
const sorts: FlowSort[] = ["end", "start", "bytes", "packets", "duration"]
const pageSizes = [50, 100, 200, 500]
/** How many Flows the server skips at most (internal/flowdata MaxFlowOffset). */
const maxOffset = 100_000
const groupBys = Object.keys(groupLabels) as FlowGroupBy[]
const directions: Direction[] = ["inbound", "outbound", "internal", "transit", "uncounted"]
const ANY = "any"
const protocols: [string, string][] = [
  ["6", "TCP"],
  ["17", "UDP"],
  ["1", "ICMP"],
  ["58", "ICMPv6"],
  ["47", "GRE"],
  ["50", "ESP"],
  ["132", "SCTP"],
]

/**
 * The Flow Explorer's state, kept in the URL next to the time range and Exporter, so a
 * filtered view can be linked to and survives a reload.
 */
function useExplorerState() {
  const [params, setParams] = useSearchParams()
  const filters: FlowFilters = Object.fromEntries(filterKeys.map((k) => [k, params.get(k) ?? ""]))
  const sortParam = params.get("sort") as FlowSort | null
  const sort: FlowSort = sortParam && sorts.includes(sortParam) ? sortParam : "end"
  const asc = params.get("order") === "asc"
  const size = pageSizes.includes(Number(params.get("size"))) ? Number(params.get("size")) : 100
  const page = Math.min(Math.max(0, Math.floor(Number(params.get(pageParam))) || 0), Math.floor(maxOffset / size))
  const group: FlowGroupBy | "" = groupBys.find((g) => g === params.get("group")) ?? ""
  const update = (changes: Record<string, string | number | undefined>) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        for (const [k, v] of Object.entries(changes)) {
          if (v === undefined || v === "" || (k === "page" && v === 0)) next.delete(k)
          else next.set(k, String(v))
        }
        return next
      },
      { replace: true },
    )
  return { filters, sort, asc, size, page, group, update }
}

export function FlowExplorerPage() {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  const exporterOptions = useQuery(exporterOptionsQuery())
  // The Exporter column says nothing when one is picked, or when there is only one.
  const exporterColumnHidden = exporter !== "" || (exporterOptions.data?.length ?? 0) <= 1
  const { filters, sort, asc, size, page, group, update } = useExplorerState()
  const wide = useMinWidth(SM)
  const [params] = useSearchParams()
  const selected = params.get("flow")
  const query = useQuery(explorerFlowsQuery(range, { exporter, filters, sort, asc, size, page, enabled: !group }))
  const groups = useQuery(explorerGroupsQuery(range, { exporter, filters, group, enabled: !!group }))
  // A group's row shows its Flows: its filter added to the others, the grouping dropped.
  const openGroup = (g: FlowGroup) => {
    const open: Record<FlowGroupBy, Record<string, string>> = {
      host: { host: g.key },
      // An Internal Peer is a Local Host: with no Local Host or Device set, the pair of
      // filters keeps its Internal Flows at either end, as its group counts them.
      peer: g.internal && !filters.host && !filters.device ? { host: g.key, remote: g.key } : { remote: g.key },
      service: { protocol: String(g.protocol), port: g.servicePort ? String(g.servicePort) : "" },
      exporter: { exporter: g.key },
    }
    update({ ...open[group as FlowGroupBy], group: undefined, page: 0 })
  }
  const onGroup = (g: FlowGroupBy | "") => update({ group: g, page: 0 })
  const total = query.data?.total ?? 0
  const pages = Math.max(1, Math.ceil(total / size))
  // An address can name a page past the end: a link from when there were more Flows, or one typed. It becomes the last one.
  const pastEnd = !group && query.isSuccess && !query.isPlaceholderData && total > 0 && page >= pages
  // The page past the end is empty, which says nothing while the last one loads.
  const seekingEnd = pastEnd || (query.isPlaceholderData && total > 0 && query.data.items.length === 0)
  useEffect(() => {
    if (pastEnd) update({ page: pages - 1 })
  })
  const rangeFrom = resolveRange(range).from
  const rawFrom = group ? groups.data?.rawFrom : query.data?.rawFrom
  const truncated = rawFrom && new Date(rawFrom) > rangeFrom
  const hostMatch = group ? groups.data?.hostMatch : query.data?.hostMatch

  return (
    <Page className="max-w-none">
      <Section
        description={<>Raw Flows, {range.phrase}.</>}
        hintLabel="Flow Explorer"
        hint="Filter, sort by a column, and click a Flow for every field the Exporter sent."
        className="gap-4"
      >
        {wide ? (
          <FilterForm
            key={filterKeys.map((k) => filters[k]).join("|")}
            filters={filters}
            onApply={(f) => update({ ...f, page: 0 })}
            group={group}
            onGroup={onGroup}
          />
        ) : (
          <PhoneFilters filters={filters} onApply={(f) => update({ ...f, page: 0 })} group={group} onGroup={onGroup} />
        )}
        {/* On a phone the directions are a row of chips. */}
        <div role="group" aria-labelledby="direction-label" className="flex flex-wrap items-center gap-1 text-sm max-sm:gap-1.5">
          <span id="direction-label" className="mr-1 text-muted-foreground max-sm:sr-only">
            Direction
          </span>
          {directions.map((d) => {
            const active = (filters.direction ?? "").split(",").filter(Boolean)
            const on = active.includes(d)
            const Icon = directionInfo[d].icon
            return (
              <Button
                key={d}
                size="sm"
                variant={wide ? (on ? "secondary" : "ghost") : on ? "default" : "outline"}
                className="max-sm:rounded-full"
                aria-pressed={on}
                onClick={() => {
                  const next = on ? active.filter((x) => x !== d) : [...active, d]
                  update({ direction: directions.filter((x) => next.includes(x)).join(","), page: 0 })
                }}
              >
                <Icon className={directionInfo[d].className} />
                {directionInfo[d].label}
              </Button>
            )
          })}
        </div>
        {hostMatch && <HostMatchNote match={hostMatch} />}
        {filters.device && (
          <p className="text-sm text-muted-foreground">
            Flows of the Device <span className="font-mono text-ident">{filters.device}</span>, at every address it used.
          </p>
        )}
        <RefreshError what={group ? "the groups" : "Flows"} query={group ? groups : query} />
        {group ? (
          groups.isPending ? (
            <SectionSkeleton rows={10} />
          ) : groups.isLoadingError ? (
            <QueryError title="Couldn't load the groups" error={groups.error} />
          ) : groups.data.groups.length === 0 ? (
            <p className="text-sm text-muted-foreground">
              {groups.data.rawFrom ? "No raw Flows match in this time range." : "No raw Flows are kept yet."}
            </p>
          ) : (
            <Refreshing loading={groups.isPlaceholderData}>
              <FlowGroupTable by={group} groups={groups.data.groups} onOpen={openGroup} />
              {groups.data.total > groups.data.groups.length && (
                <p className="pt-2 text-xs text-muted-foreground">
                  The {formatNumber(groups.data.groups.length)} with the most bytes, of {formatNumber(groups.data.total)}.
                </p>
              )}
            </Refreshing>
          )
        ) : query.isPending || seekingEnd ? (
          <SectionSkeleton rows={10} />
        ) : query.isLoadingError ? (
          <QueryError title="Couldn't load Flows" error={query.error} />
        ) : query.data.items.length === 0 ? (
          <p className="text-sm text-muted-foreground">
            {query.data.rawFrom ? "No raw Flows match in this time range." : "No raw Flows are kept yet."}
          </p>
        ) : (
          <Refreshing loading={query.isPlaceholderData}>
            <FlowTable
              listBelow={LG}
              items={query.data.items}
              sort={{
                by: { key: sort, asc },
                // The sorted column again flips it; another starts with its largest.
                onSort: (key) => update({ sort: key, order: key === sort && !asc ? "asc" : undefined, page: 0 }),
              }}
              onSelect={(f) => update({ flow: f.id })}
              hidden={exporterColumnHidden ? ["exporter"] : []}
            />
          </Refreshing>
        )}
        {!group && !seekingEnd && query.data && query.data.total > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-3 text-sm">
            <span className="text-muted-foreground tabular-nums">
              {formatNumber(page * size + 1)}–{formatNumber(Math.min(total, (page + 1) * size))} of {formatNumber(total)} Flows
            </span>
            <div className="flex items-center gap-2">
              <Select value={String(size)} onValueChange={(v) => update({ size: v === "100" ? undefined : v, page: 0 })}>
                <SelectTrigger size="sm" aria-label="Flows per page">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {pageSizes.map((n) => (
                    <SelectItem key={n} value={String(n)}>
                      {n} per page
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <Button size="icon-sm" variant="outline" aria-label="Previous page" disabled={page === 0} onClick={() => update({ page: page - 1 })}>
                <ChevronLeft />
              </Button>
              <span className="tabular-nums">
                {formatNumber(page + 1)} / {formatNumber(pages)}
              </span>
              <Button
                size="icon-sm"
                variant="outline"
                aria-label="Next page"
                disabled={page + 1 >= pages || (page + 1) * size > maxOffset}
                onClick={() => update({ page: page + 1 })}
              >
                <ChevronRight />
              </Button>
            </div>
          </div>
        )}
        {truncated && (
          <p className="text-xs text-muted-foreground">
            Raw Flows are only kept from {formatDateTime(rawFrom)}, so older Flows in this time range aren't
            available.
          </p>
        )}
        {group && groups.data?.cappedFrom && (
          <p className="text-xs text-muted-foreground">
            Peers are summed over the last 7 days of this time range, from {formatDateTime(groups.data.cappedFrom)}.
          </p>
        )}
      </Section>
      <FlowDetailSheet id={selected} onClose={() => update({ flow: undefined })} />
    </Page>
  )
}

/** The filters on a phone, in a sheet that closes once they are applied. */
function PhoneFilters({ filters, onApply, group, onGroup }: FilterFormProps) {
  const [open, setOpen] = useState(false)
  return (
    <div>
      <FilterSheet
        set={filterKeys.filter((k) => k !== "direction" && filters[k]).length + (group ? 1 : 0)}
        description="Flows that match every filter set here."
        open={open}
        onOpenChange={setOpen}
      >
        <FilterForm
          filters={filters}
          onApply={(f) => {
            onApply(f)
            setOpen(false)
          }}
          group={group}
          onGroup={(g) => {
            onGroup(g)
            setOpen(false)
          }}
        />
      </FilterSheet>
    </div>
  )
}

type FilterFormProps = {
  filters: FlowFilters
  onApply: (f: FlowFilters) => void
  group: FlowGroupBy | ""
  onGroup: (g: FlowGroupBy | "") => void
}

/** The text filters, applied together when submitted; Group by applies at once. */
function FilterForm({ filters, onApply, group, onGroup }: FilterFormProps) {
  const [draft, setDraft] = useState<FlowFilters>(filters)
  const set = (k: keyof FlowFilters) => (e: React.ChangeEvent<HTMLInputElement>) => setDraft({ ...draft, [k]: e.target.value })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    onApply({ ...draft, country: draft.country?.trim().toUpperCase() })
  }
  const active = filterKeys.some((k) => k !== "direction" && filters[k])
  return (
    <form noValidate onSubmit={submit} className="grid grid-cols-2 gap-3 lg:grid-cols-[repeat(8,minmax(0,1fr))_auto]">
      <Field id="f-host" label="Local Host">
        <Input
          id="f-host"
          value={draft.host}
          onChange={set("host")}
          placeholder="name, address or prefix"
          title="A Host Name (a Host Label, or part of a reverse DNS name), an address, or a prefix"
          className="font-mono"
        />
      </Field>
      <Field id="f-remote" label="Remote IP">
        <Input id="f-remote" value={draft.remote} onChange={set("remote")} placeholder="e.g. 1.1.1.1" className="font-mono" />
      </Field>
      <Field id="f-domain" label="Domain">
        <Input
          id="f-domain"
          value={draft.domain}
          onChange={set("domain")}
          placeholder="e.g. bbc.co.uk"
          title="A name looked up in DNS: Flows to it and its subdomains. - for Flows nobody looked up."
          className="font-mono"
        />
      </Field>
      <Field id="f-asn" label="ASN">
        <Input id="f-asn" inputMode="numeric" value={draft.asn} onChange={set("asn")} placeholder="e.g. 15169" />
      </Field>
      <Field id="f-country" label="Country">
        <Input id="f-country" value={draft.country} onChange={set("country")} placeholder="e.g. DE" maxLength={2} />
      </Field>
      <Field id="f-protocol" label="Protocol">
        <Select value={draft.protocol || ANY} onValueChange={(v) => setDraft({ ...draft, protocol: v === ANY ? "" : v })}>
          <SelectTrigger id="f-protocol" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ANY}>Any</SelectItem>
            {protocols.map(([value, label]) => (
              <SelectItem key={value} value={value}>
                {label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      <Field id="f-port" label="Port">
        <Input id="f-port" inputMode="numeric" value={draft.port} onChange={set("port")} placeholder="e.g. 443" />
      </Field>
      <Field id="f-group" label="Group by">
        <Select value={group || ANY} onValueChange={(v) => onGroup(v === ANY ? "" : (v as FlowGroupBy))}>
          <SelectTrigger id="f-group" className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ANY}>No grouping</SelectItem>
            {groupBys.map((g) => (
              <SelectItem key={g} value={g}>
                {groupLabels[g]}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      </Field>
      <div className="flex items-end gap-2">
        <Button type="submit" size="sm">
          Filter
        </Button>
        {active && (
          <Button
            type="button"
            size="sm"
            variant="ghost"
            onClick={() => onApply({ host: "", device: "", remote: "", domain: "", asn: "", country: "", protocol: "", port: "" })}
          >
            <X />
            Clear
          </Button>
        )}
      </div>
    </form>
  )
}

/** What a Host Name in the Local Host filter stood for. */
function HostMatchNote({ match }: { match: NonNullable<FlowPage["hostMatch"]> }) {
  if (match.hosts.length === 0) {
    return (
      <p className="text-sm text-muted-foreground">
        No Local Host in this time range has a Host Name like “{match.name}”. Names are Host Labels and reverse DNS names;
        an address or prefix works too.
      </p>
    )
  }
  const shown = match.hosts.slice(0, 5)
  return (
    <p className="text-xs text-muted-foreground">
      “{match.name}” matches {match.hosts.length === 1 ? "one Local Host" : `${match.hosts.length} Local Hosts`}:{" "}
      {shown.map((h) => `${h.name} (${h.host})`).join(", ")}
      {match.hosts.length > shown.length && `, and ${match.hosts.length - shown.length} more`}.
    </p>
  )
}
