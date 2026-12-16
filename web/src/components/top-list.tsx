import { Link, useLocation } from "react-router"

import { BarList, BarRow } from "@/components/bar-list"
import { HostLink } from "@/components/host"
import { RemoteIPLink } from "@/components/remote"
import { ReverseDNS } from "@/components/reverse-dns"
import { ServicePort } from "@/components/service-port"
import type { TopDimension, TopItem } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { useDeviceLabels } from "@/lib/devices"
import { protocolName } from "@/lib/format"
import { useHostNames } from "@/lib/hosts"
import { explorerFor } from "@/lib/explorer-link"
import { useReverseDNS } from "@/lib/reverse-dns"
import { serviceKey, useServiceNames } from "@/lib/services"

/** Text labels; hosts, Remote IPs and ports are rendered as links and names instead. */
function itemLabel(dimension: TopDimension, item: TopItem) {
  switch (dimension) {
    case "protocols":
      return protocolName(item.protocol)
    case "countries":
      return item.country ? `${countryName(item.country)} (${item.country})` : "Unknown"
    case "asns":
      return item.asn ? `AS${item.asn}${item.asnOrg ? ` ${item.asnOrg}` : ""}` : "Unknown"
    default:
      return ""
  }
}

/** A row's React key, from every field a list can be by. A field missing here gives that list's rows one key. */
function itemKey(item: TopItem) {
  return `${item.mac}/${item.host}/${item.remoteIp}/${item.protocol}/${item.servicePort}/${item.country}/${item.asn}`
}

/** Bars for the top items of one dimension. Rows link to their pages with `search` (the page's own by default), e.g. to carry a window. */
export function TopList({
  dimension,
  items,
  mono = true,
  search: searchOverride,
  updatedAt,
}: {
  dimension: TopDimension
  items: TopItem[]
  mono?: boolean
  search?: string
  /** When the list was fetched, shown under it. */
  updatedAt?: number
}) {
  const location = useLocation()
  const search = searchOverride ?? location.search
  const names = useReverseDNS(dimension === "remotes" ? items.map((i) => i.remoteIp ?? "") : [])
  const hostNames = useHostNames(dimension === "hosts" || dimension === "devices" ? items.map((i) => i.host ?? "") : [])
  const deviceLabels = useDeviceLabels()
  const serviceNames = useServiceNames(
    dimension === "ports" ? items.map((i) => ({ protocol: i.protocol, port: i.servicePort })) : [],
  )
  if (items.length === 0) return <p className="text-sm text-muted-foreground">No Flows in this time range yet.</p>

  const label = (item: TopItem) => {
    switch (dimension) {
      case "hosts":
      case "devices":
        return (
          <HostLink
            search={search}
            host={item.host ?? ""}
            name={hostNames[item.host ?? ""]}
            exporterHost={item.localIsExporterHost}
            addresses={item.addresses}
            device={item.mac ? { mac: item.mac, vendor: item.vendor, privateMac: item.privateMac, label: deviceLabels[item.mac] } : undefined}
          />
        )
      case "remotes":
        return (
          <>
            <RemoteIPLink search={search} ip={item.remoteIp ?? ""} className="shrink-0 font-mono text-ident underline-offset-4 hover:underline" />
            <ReverseDNS name={names[item.remoteIp ?? ""]} className="min-w-0" />
          </>
        )
      case "countries":
        // Unknown ("") has no filter to open.
        if (!item.country) break
        return (
          <Link
            to={explorerFor(search, { country: item.country })}
            className="truncate underline-offset-4 hover:underline"
            title={`Flows with ${itemLabel(dimension, item)}`}
          >
            {itemLabel(dimension, item)}
          </Link>
        )
      case "ports":
        return (
          <ServicePort
            protocol={item.protocol}
            port={item.servicePort}
            name={serviceNames[serviceKey(item.protocol, item.servicePort)]}
          />
        )
    }
    const text = itemLabel(dimension, item)
    return (
      <span className={mono ? "truncate font-mono text-ident" : "truncate"} title={text}>
        {text}
      </span>
    )
  }

  return (
    <BarList updatedAt={updatedAt}>
      {items.map((item) => (
        <BarRow
          key={itemKey(item)}
          label={label(item)}
          total={item.totalBytes}
          received={item.receivedBytes}
          sent={item.sentBytes + item.internalBytes}
          max={items[0].totalBytes}
          estimated={item.estimatedBytes}
        />
      ))}
    </BarList>
  )
}
