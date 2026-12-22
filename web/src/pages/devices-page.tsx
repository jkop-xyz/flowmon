import { useQuery } from "@tanstack/react-query"
import { Pencil, Trash2 } from "lucide-react"
import { useState } from "react"
import { Link, useLocation, useSearchParams } from "react-router"

import { LabelForm } from "@/components/host-label-form"
import { AddButton } from "@/components/add-button"
import { bytesColumns, type BytesColumn } from "@/components/bytes-table"
import { NamedHost, PlainAddress } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { FormError, Page, QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { Input } from "@/components/ui/input"
import { TableCell, TableRow } from "@/components/ui/table"
import { fetchQuietDevices, createHostLabel, deleteHostLabel, fetchTop, type HostLabel } from "@/lib/api"
import { useExporterFilter } from "@/lib/exporter-filter"
import { bytesOf } from "@/lib/format"
import { hostPath, useHostLabels, useLabelInvalidation, localHostPath } from "@/lib/hosts"
import { useLocalNames } from "@/lib/names"
import { macMatches, useDeviceLabels } from "@/lib/devices"
import { sortRows, useSort } from "@/lib/sort"
import { pivotSearch } from "@/lib/tabs"
import { resolveRange, useTimeRange, pollEvery } from "@/lib/time-range"
import { useSaveMutation } from "@/lib/query-client"

export function LocalHostsPage() {
  const { range } = useTimeRange()
  const { exporter } = useExporterFilter()
  // By Device unless the page asks for addresses (?by=address). The search box's "show all" fills the filter (?q=).
  const [params, setParams] = useSearchParams()
  const qParam = params.get("q") ?? ""
  const [filter, setFilter] = useState(qParam)
  // The search box's "show all" can land here when the page is already open: follow ?q=.
  const [seenQ, setSeenQ] = useState(qParam)
  if (seenQ !== qParam) {
    setSeenQ(qParam)
    setFilter(qParam)
  }
  const dimension = params.get("by") === "address" ? "hosts" : "devices"
  const { search } = useLocation()
  const setBy = (by: "device" | "address") =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        if (by === "address") next.set("by", "address")
        else next.delete("by")
        return next
      },
      { replace: true },
    )
  const query = useQuery({
    queryKey: ["top", dimension, range.value, exporter, "all"],
    queryFn: ({ signal }) => fetchTop(dimension, { ...resolveRange(range), exporter }, signal, 300),
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  const quiet = useQuery({
    queryKey: ["quiet-devices", range.value],
    queryFn: ({ signal }) => fetchQuietDevices(resolveRange(range), signal),
    enabled: dimension === "devices" && !exporter,
    refetchInterval: pollEvery(range, 60_000),
    placeholderData: (previous) => previous,
  })
  const items = query.data?.result.items ?? []
  const names = useLocalNames([...items.map((i) => i.host ?? ""), ...(quiet.data?.devices ?? []).map((d) => d.address)])
  const deviceLabels = useDeviceLabels()
  const [sort, onSort] = useSort<"host" | BytesColumn>({ key: "total", asc: false }, ["host"])
  const needle = filter.trim().toLowerCase()
  const filtered = needle
    ? items.filter(
        (i) =>
          i.host?.toLowerCase().includes(needle) ||
          macMatches(i.mac, needle) ||
          (i.mac && deviceLabels[i.mac]?.toLowerCase().includes(needle)) ||
          i.vendor?.toLowerCase().includes(needle) ||
          names[i.host ?? ""]?.name?.toLowerCase().includes(needle),
      )
    : items
  const quietShown =
    dimension === "devices" && !exporter
      ? (quiet.data?.devices ?? []).filter(
          (d) =>
            !items.some((i) => i.mac === d.mac) &&
            (!needle ||
              d.address.includes(needle) ||
              macMatches(d.mac, needle) ||
              deviceLabels[d.mac]?.toLowerCase().includes(needle) ||
              d.vendor?.toLowerCase().includes(needle)),
        )
      : []
  const shown = sortRows(
    filtered,
    (i) => (sort.key === "host" ? ((i.mac && deviceLabels[i.mac]) || names[i.host ?? ""]?.name || i.host) : bytesOf(i, sort.key)),
    sort.asc,
  )
  const rows = [...shown.map((it) => ({ it, quiet: false as const })), ...quietShown.map((d) => ({ d, quiet: true as const }))]
  const bytes = bytesColumns((r: (typeof rows)[number]) => (r.quiet ? undefined : r.it))

  return (
    <Page refreshing={query.isPlaceholderData || quiet.isPlaceholderData}>
      <Section
        description={<>The busiest Local Hosts by bytes sent and received, {range.phrase}.</>}
        hintLabel="Devices"
        hint={
          <>
            Includes Internal traffic.{" "}
            {dimension === "devices"
              ? "By Device: the addresses one MAC used count as one, named by the address it used last. Traffic without a known MAC, such as traffic from before Flowmon knew Devices, counts by address, or by Host Label prefix."
              : "By address: each address on its own, except that the addresses in a Host Label's prefix count as one."}
          </>
        }
        action={
          <>
            <div className="flex rounded-md border p-0.5" role="group" aria-label="List by">
              {(["device", "address"] as const).map((by) => (
                <Button
                  key={by}
                  size="sm"
                  variant={(by === "device") === (dimension === "devices") ? "secondary" : "ghost"}
                  className="h-7"
                  aria-pressed={(by === "device") === (dimension === "devices")}
                  onClick={() => setBy(by)}
                >
                  {by === "device" ? "By Device" : "By address"}
                </Button>
              ))}
            </div>
            <Input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder="Filter by name, address or MAC"
              aria-label="Filter Local Hosts"
              className="h-8 w-48 sm:w-64"
            />
          </>
        }
      >
        {query.isPending ? (
          <SectionSkeleton rows={8} />
        ) : query.isError ? (
          <QueryError title="Couldn't load Local Hosts" error={query.error} />
        ) : items.length === 0 && quietShown.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Flows in this time range yet.</p>
        ) : shown.length === 0 && quietShown.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Local Host matches “{filter.trim()}”.</p>
        ) : (
          <ResponsiveTable
            label={dimension === "devices" ? "Devices" : "Local Hosts"}
            rows={rows}
            rowKey={(r) => (r.quiet ? `quiet/${r.d.mac}` : `${r.it.mac}/${r.it.host}`)}
            columns={[
              {
                id: "host",
                header: dimension === "devices" ? "Device" : "Local Host",
                sort: "host",
                className: "max-w-80",
                cell: (r) =>
                  r.quiet ? (
                    <NamedHost address={r.d.address} device={{ mac: r.d.mac, vendor: r.d.vendor, privateMac: r.d.privateMac }} />
                  ) : (
                    <NamedHost
                      address={r.it.host ?? ""}
                      exporterHost={r.it.localIsExporterHost}
                      addresses={r.it.addresses}
                      device={r.it.mac ? { mac: r.it.mac, vendor: r.it.vendor, privateMac: r.it.privateMac } : undefined}
                    />
                  ),
                phone: "title",
              },
              {
                id: "who",
                header: "Vendor",
                desktop: false,
                cell: (r) => (r.quiet ? "No traffic seen" : (r.it.vendor ?? <PlainAddress value={r.it.host ?? ""} />)),
                phone: "detail",
              },
              bytes.inOut,
              dimension === "devices" && {
                id: "last-seen",
                header: "Last seen",
                th: { className: "w-32" },
                className: "text-sm text-muted-foreground",
                cell: (r) =>
                  r.quiet ? (
                    <TimeAgo iso={r.d.lastSeen} now={quiet.dataUpdatedAt} />
                  ) : r.it.lastSeen ? (
                    <TimeAgo iso={r.it.lastSeen} now={query.dataUpdatedAt} />
                  ) : (
                    "–"
                  ),
                phone: { slot: "detail", cell: (r) => (r.quiet ? <TimeAgo iso={r.d.lastSeen} now={quiet.dataUpdatedAt} /> : r.it.lastSeen && <TimeAgo iso={r.it.lastSeen} now={query.dataUpdatedAt} />) },
              },
              bytes.received,
              bytes.sent,
              bytes.total,
            ]}
            sort={{ by: sort, onSort }}
            open={(r) => ({
              to: r.quiet
                ? localHostPath(r.d.address, r.d.mac) + pivotSearch(search)
                : localHostPath(r.it.host ?? "", r.it.mac ?? names[r.it.host ?? ""]?.device?.mac) + pivotSearch(search),
            })}
            desktopRow={(r, cells) =>
              r.quiet ? (
                // A quiet Device has no bytes: one cell says why, where the three byte columns are.
                <TableRow>
                  {cells.slice(0, -3)}
                  <TableCell colSpan={3} className="text-right text-sm text-muted-foreground">
                    No traffic seen, only on the network
                  </TableCell>
                </TableRow>
              ) : (
                <TableRow>{cells}</TableRow>
              )
            }
          />
        )}
      </Section>
      <HostLabelsCard />
    </Page>
  )
}

/** Every Host Label, with a form to add one. */
function HostLabelsCard() {
  const canLabel = useCan("labels:write")
  const labels = useHostLabels()
  const [adding, setAdding] = useState(false)
  const { search } = useLocation()
  const opens = useOpenRows()
  // The Host Label whose row is the form that changes it, on a desktop.
  const [editing, setEditing] = useState<string>()
  const labelTo = (l: HostLabel) => hostPath(l.prefix) + search
  const [sort, onSort] = useSort<"name" | "prefix" | "changed">({ key: "name", asc: true }, ["name", "prefix"])
  const rows = sortRows(
    labels.data?.labels ?? [],
    (l) => (sort.key === "name" ? l.name : sort.key === "prefix" ? l.prefix : new Date(l.updatedAt).getTime()),
    sort.asc,
  )
  return (
    <Section
      title="Host Labels"
      description="Name a Local Host, or a prefix so that its rotating addresses count as one."
      hint="A Host Label wins over reverse DNS; the longest matching prefix wins over a shorter one."
      action={!adding && canLabel && (
        <AddButton noun="label" onClick={() => setAdding(true)} />
      )}
      className="gap-4"
    >
      {adding && (
        <Section sub title="Add label">
          <LabelForm onDone={() => setAdding(false)} />
        </Section>
      )}
      {labels.isPending ? (
        <SectionSkeleton rows={3} />
      ) : labels.isError ? (
        <QueryError title="Couldn't load Host Labels" error={labels.error} />
      ) : labels.data.labels.length === 0 ? (
        !adding && (
          <p className="text-sm text-muted-foreground">
            No Host Labels yet. Name a Local Host, or a prefix so that a host's rotating addresses count as one Local Host. A
            Host Label wins over reverse DNS; the longest matching prefix wins over a shorter one.
          </p>
        )
      ) : (
        <ResponsiveTable
          label="Host Labels"
          rows={rows}
          rowKey={(l) => l.id}
          columns={[
            { id: "name", header: "Name", sort: "name", className: "max-w-64 truncate", td: (l) => ({ title: l.name }), cell: (l) => l.name, phone: "title" },
            {
              id: "prefix",
              header: "Address or prefix",
              sort: "prefix",
              cell: (l) => (
                <Link to={labelTo(l)} className="font-mono text-ident underline-offset-4 hover:underline">
                  {l.prefix}
                </Link>
              ),
              phone: { slot: "detail", cell: (l) => <span className="font-mono text-ident">{l.prefix}</span> },
            },
            {
              id: "changed",
              header: "Changed",
              sort: "changed",
              className: "text-muted-foreground",
              cell: (l) => <TimeAgo iso={l.updatedAt} now={labels.dataUpdatedAt} />,
              phone: "detail",
            },
            {
              id: "actions",
              header: <span className="sr-only">Actions</span>,
              th: { className: "w-0" },
              cell: (l) => <LabelActions label={l} onEdit={() => setEditing(l.id)} />,
              phone: "hidden",
            },
          ]}
          sort={{ by: sort, onSort }}
          open={(l) => (canLabel ? opens(l.id, <LabelPanel label={l} />) : { to: labelTo(l) })}
          desktopRow={(l, cells) =>
            editing === l.id ? (
              <TableRow>
                <TableCell colSpan={cells.length}>
                  <LabelForm label={l} onDone={() => setEditing(undefined)} />
                </TableCell>
              </TableRow>
            ) : (
              <TableRow>{cells}</TableRow>
            )
          }
        />
      )}
    </Section>
  )
}

/** An opened Host Label on a phone: its actions, or the form that changes it. */
function LabelPanel({ label }: { label: HostLabel }) {
  const { search } = useLocation()
  const [editing, setEditing] = useState(false)
  if (editing) return <LabelForm label={label} onDone={() => setEditing(false)} />
  return (
    <div className="flex items-center justify-between gap-2">
      <Link to={{ pathname: hostPath(label.prefix), search }} className="text-sm underline-offset-4 hover:underline">
        Open {label.prefix}
      </Link>
      <LabelActions label={label} onEdit={() => setEditing(true)} />
    </div>
  )
}

/** Edit and Remove for a Host Label, for a user who may change labels. */
function LabelActions({ label, onEdit }: { label: HostLabel; onEdit: () => void }) {
  const canLabel = useCan("labels:write")
  const invalidate = useLabelInvalidation()
  const confirm = useConfirm()
  const remove = useSaveMutation({
    mutationFn: () => deleteHostLabel(label.id),
    onSuccess: invalidate,
  }, {
    success: `Host Label ${label.name} removed.`,
    undo: async () => {
      await createHostLabel({ prefix: label.prefix, name: label.name })
      invalidate()
    },
    failed: `Couldn't remove ${label.name}`,
  })
  return (
    <>
      <div className={canLabel ? "flex justify-end gap-1" : "hidden"}>
        <Button size="icon-sm" variant="ghost" aria-label={`Edit ${label.name}`} onClick={onEdit}>
          <Pencil />
        </Button>
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label={`Remove ${label.name}`}
          disabled={remove.isPending}
          onClick={async () => {
            const ok = await confirm({
              title: `Remove the Host Label ${label.name}?`,
              body: <p>{label.prefix} loses the name {label.name}. Add the label again to bring it back.</p>,
              confirmLabel: "Remove label",
              destructive: true,
            })
            if (ok) remove.mutate()
          }}
        >
          <Trash2 />
        </Button>
      </div>
      <FormError error={remove.error} />
    </>
  )
}

/** Adds a Host Label, or changes one. */
