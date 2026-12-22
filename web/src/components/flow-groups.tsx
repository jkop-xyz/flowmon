import { PlainAddress } from "@/components/named"
import { ResponsiveTable, type ListRow } from "@/components/responsive-table"
import { ServicePort } from "@/components/service-port"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import type { FlowGroup, FlowGroupBy, ServiceName } from "@/lib/api"
import { groupLabels } from "@/lib/flows"
import { formatBytes, formatNumber } from "@/lib/format"
import { useExporterName, useLocalName, useRemoteName } from "@/lib/names"
import { serviceKey, useServiceNames } from "@/lib/services"

/** A group with an empty key is the Flows without that end, which no filter picks out. */
const opens = (by: FlowGroupBy, g: FlowGroup) => by === "service" || g.key !== ""

/** A name with its address beside it: groups of one kind often share a name, such as a vendor's. */
function NameAndAddress({ name, address }: { name?: string; address: string }) {
  if (!name) return <PlainAddress value={address} />
  return (
    <span className="flex min-w-0 items-baseline gap-2">
      <span className="truncate">{name}</span>
      <span className="shrink-0 font-mono text-ident text-muted-foreground">{address}</span>
    </span>
  )
}

function LocalGroupName({ address }: { address: string }) {
  return <NameAndAddress name={useLocalName(address).name} address={address} />
}

function RemoteGroupName({ address }: { address: string }) {
  return <NameAndAddress name={useRemoteName(address).name} address={address} />
}

function ExporterGroupName({ address }: { address: string }) {
  return <NameAndAddress name={useExporterName(address).name} address={address} />
}

function GroupName({ by, g, services }: { by: FlowGroupBy; g: FlowGroup; services: Record<string, ServiceName> }) {
  if (by === "service") {
    return (
      <ServicePort protocol={g.protocol} port={g.servicePort} name={services[serviceKey(g.protocol, g.servicePort)]} />
    )
  }
  if (!g.key) return <span className="text-muted-foreground">No {groupLabels[by]} (Transit Flows)</span>
  if (by === "exporter") return <ExporterGroupName address={g.key} />
  if (by === "host" || g.internal) return <LocalGroupName address={g.key} />
  return <RemoteGroupName address={g.key} />
}

/**
 * Flows summed by one end, by Service or by Exporter, the most bytes first. A row opens the
 * Flows of its group.
 */
export function FlowGroupTable({
  by,
  groups,
  onOpen,
}: {
  by: FlowGroupBy
  groups: FlowGroup[]
  onOpen: (g: FlowGroup) => void
}) {
  const services = useServiceNames(
    by === "service" ? groups.map((g) => ({ protocol: g.protocol, port: g.servicePort })) : [],
  )
  const key = (g: FlowGroup) => `${g.key}/${g.protocol}/${g.servicePort}`
  const listRow = (g: FlowGroup): ListRow => {
    const row = {
      title: <GroupName by={by} g={g} services={services} />,
      value: formatBytes(g.bytes),
      detail: `${formatNumber(g.flows)} ${g.flows === 1 ? "Flow" : "Flows"} · ${formatNumber(g.packets)} packets`,
    }
    return opens(by, g) ? { ...row, onOpen: () => onOpen(g) } : row
  }
  return (
    <ResponsiveTable
      label={`Flows by ${groupLabels[by]}`}
      rows={groups}
      rowKey={key}
      listRow={listRow}
      head={
        <TableRow>
          <TableHead>{groupLabels[by]}</TableHead>
          <TableHead className="text-right">Flows</TableHead>
          <TableHead className="text-right">Bytes</TableHead>
          <TableHead className="text-right">Packets</TableHead>
        </TableRow>
      }
    >
      {groups.map((g) => {
        const name = <GroupName by={by} g={g} services={services} />
        return (
          <TableRow
            key={key(g)}
            className={opens(by, g) ? "cursor-pointer" : undefined}
            onClick={(e) => e.currentTarget.querySelector<HTMLElement>("[data-open-group]")?.click()}
          >
            <TableCell className="max-w-72">
              {opens(by, g) ? (
                <button
                  type="button"
                  data-open-group
                  className="block max-w-full truncate rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                  onClick={(e) => {
                    e.stopPropagation()
                    onOpen(g)
                  }}
                >
                  {name}
                  <span className="sr-only">: show these Flows</span>
                </button>
              ) : (
                name
              )}
            </TableCell>
            <TableCell className="text-right tabular-nums">{formatNumber(g.flows)}</TableCell>
            <TableCell className="text-right tabular-nums">{formatBytes(g.bytes)}</TableCell>
            <TableCell className="text-right tabular-nums">{formatNumber(g.packets)}</TableCell>
          </TableRow>
        )
      })}
    </ResponsiveTable>
  )
}
