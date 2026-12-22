import { NameWithAddress } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { ServicePort } from "@/components/service-port"
import { TableRow } from "@/components/ui/table"
import type { FlowGroup, FlowGroupBy, ServiceName } from "@/lib/api"
import { groupLabels } from "@/lib/flows"
import { formatBytes, formatNumber } from "@/lib/format"
import { useExporterName, useLocalName, useRemoteName } from "@/lib/names"
import { serviceKey, useServiceNames } from "@/lib/services"

/** A group with an empty key is the Flows without that end, which no filter picks out. */
const opens = (by: FlowGroupBy, g: FlowGroup) => by === "service" || g.key !== ""

// Groups of one kind often share a name, such as a vendor's, so each shows its address.
function LocalGroupName({ address }: { address: string }) {
  return <NameWithAddress address={address} found={useLocalName(address)} />
}

function RemoteGroupName({ address }: { address: string }) {
  return <NameWithAddress address={address} found={useRemoteName(address)} />
}

function ExporterGroupName({ address }: { address: string }) {
  return <NameWithAddress address={address} found={useExporterName(address)} />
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
  return (
    <ResponsiveTable
      label={`Flows by ${groupLabels[by]}`}
      rows={groups}
      rowKey={key}
      columns={[
        {
          id: "name",
          header: groupLabels[by],
          className: "max-w-72",
          cell: (g) =>
            opens(by, g) ? (
              <button
                type="button"
                data-open-group
                className="block max-w-full truncate rounded-sm text-left outline-none hover:underline focus-visible:ring-2 focus-visible:ring-ring"
                onClick={(e) => {
                  e.stopPropagation()
                  onOpen(g)
                }}
              >
                <GroupName by={by} g={g} services={services} />
                <span className="sr-only">: show these Flows</span>
              </button>
            ) : (
              <GroupName by={by} g={g} services={services} />
            ),
          phone: { slot: "title", cell: (g) => <GroupName by={by} g={g} services={services} /> },
        },
        {
          id: "flows",
          header: "Flows",
          numeric: true,
          cell: (g) => formatNumber(g.flows),
          phone: { slot: "detail", cell: (g) => `${formatNumber(g.flows)} ${g.flows === 1 ? "Flow" : "Flows"}` },
        },
        { id: "bytes", header: "Bytes", numeric: true, cell: (g) => formatBytes(g.bytes), phone: "value" },
        {
          id: "packets",
          header: "Packets",
          numeric: true,
          cell: (g) => formatNumber(g.packets),
          phone: { slot: "detail", cell: (g) => `${formatNumber(g.packets)} packets` },
        },
      ]}
      open={(g) => (opens(by, g) ? { onOpen: () => onOpen(g) } : {})}
      // A click anywhere on a group's row opens it, as its name's button does.
      desktopRow={(g, cells) => (
        <TableRow
          className={opens(by, g) ? "cursor-pointer" : undefined}
          onClick={(e) => e.currentTarget.querySelector<HTMLElement>("[data-open-group]")?.click()}
        >
          {cells}
        </TableRow>
      )}
    />
  )
}
