import type { ReactNode } from "react"
import { Link, useLocation } from "react-router"

import { Badge } from "@/components/ui/badge"
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip"
import { exporterPath } from "@/lib/anchors"
import { localHostPath } from "@/lib/hosts"
import { flowmonSource } from "@/lib/logs"
import { useExporterName, useLocalName, useRemoteName, useSourceName, type AddressName } from "@/lib/names"
import { sourcesLink } from "@/lib/sources"
import { pivotSearch } from "@/lib/tabs"
import { cn } from "@/lib/utils"

/**
 * Things by their names: an address with its best name, an Exporter or a Data Source
 * by name. An internal ID never shows. Each looks its own name up (lib/names), so a table
 * just puts one in a cell.
 */

const placeholder = "inline-block h-3 w-24 animate-pulse rounded bg-muted"

/** A name on its way: a pulsing bar that says `what` to a screen reader. */
export function NamePending({ what, className }: { what: "Loading" | "Resolving"; className?: string }) {
  return (
    <span className={cn(placeholder, className)}>
      <span className="sr-only">{what}</span>
    </span>
  )
}

/** Shows `text` as a tooltip that opens on focus as well as hover, so a keyboard or touch user reaches it too. */
function Tip({ text, children }: { text: string; children: ReactNode }) {
  return (
    <TooltipProvider>
      <Tooltip>
        <TooltipTrigger asChild>{children}</TooltipTrigger>
        <TooltipContent>{text}</TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

/**
 * An address as a link: its name with the address under it in a quieter style, or, `tight`,
 * the name alone with the address in its tooltip (which keyboard focus opens). The accessible
 * name holds both.
 */
function AddressLink({
  to,
  address,
  found,
  detail,
  tight,
  className,
}: {
  to: { pathname: string; search: string }
  address: string
  found: AddressName
  /** Said after the address: "3 addresses". */
  detail?: string
  tight?: boolean
  className?: string
}) {
  const addressLine = detail ? `${address} · ${detail}` : address
  const name = found.name
  if (tight) {
    const link = (
      <Link
        to={to}
        aria-label={name ? `${name}, ${addressLine}` : undefined}
        className={cn("block truncate underline-offset-4 hover:underline", !name && "font-mono text-ident", className)}
      >
        {name ?? address}
      </Link>
    )
    return name ? <Tip text={`${name} · ${addressLine}`}>{link}</Tip> : link
  }
  return (
    <Link
      to={to}
      aria-label={name ? `${name}, ${addressLine}` : undefined}
      className={cn("flex min-w-0 flex-col underline-offset-4 hover:underline", className)}
    >
      {name ? (
        <>
          <span className="truncate text-sm" title={name}>
            {name}
          </span>
          <span className="truncate font-mono text-ident text-muted-foreground" title={found.device ? `${addressLine} · ${found.device.mac}` : addressLine}>
            {addressLine}
          </span>
        </>
      ) : (
        <>
          <span className="truncate font-mono text-ident" title={address}>
            {address}
          </span>
          {detail && <span className="truncate text-xs text-muted-foreground">{detail}</span>}
          {found.pending && <NamePending what="Resolving" />}
        </>
      )}
    </Link>
  )
}

const addressCount = (n?: number) => (n ? `${n} ${n === 1 ? "address" : "addresses"}` : undefined)

/**
 * A Local Host or Device: an address, or a Host Label's prefix. It links to the Device that
 * used the address last, else to the Local Host's page.
 */
export function NamedHost({
  address,
  device,
  dnsOnly,
  exporterHost,
  addresses,
  tight,
  search,
  className,
}: {
  address: string
  /**
   * The Device the row stands for, when it is listed by Device; else the one that used the
   * address last. `null` leaves the Device out: a list on that Device's own page.
   */
  device?: { mac: string; vendor?: string; privateMac?: boolean } | null
  /** Names it by reverse DNS only, leaving out a Host Label that every address in its prefix would repeat. */
  dnsOnly?: boolean
  exporterHost?: boolean
  /** How many addresses a Host Label's prefix, or a Device, merges. */
  addresses?: number
  tight?: boolean
  /** The query string its link carries; the page's own, without its tab and grouping, by default. */
  search?: string
  className?: string
}) {
  const location = useLocation()
  const found = useLocalName(address, { device, dnsOnly })
  const mac = found.device?.mac
  return (
    <span className={cn("flex min-w-0 items-center gap-2", className)}>
      <AddressLink
        to={{ pathname: localHostPath(address, mac), search: search ?? pivotSearch(location.search) }}
        address={address}
        found={found}
        detail={addressCount(addresses)}
        tight={tight}
      />
      {exporterHost && <Badge variant="outline">Exporter Host</Badge>}
      {device?.privateMac && (
        <Badge variant="outline" title="A randomized MAC address: it may change, so this Device may show up again under another one">
          Private address
        </Badge>
      )}
    </span>
  )
}

/**
 * A Remote IP: its reverse DNS name, else the name it was looked up as (`answer`, when the
 * row knows it). When both exist the looked-up name shows under the address.
 */
export function NamedRemote({
  address,
  answer,
  tight,
  search,
  className,
}: {
  address: string
  answer?: string
  tight?: boolean
  search?: string
  className?: string
}) {
  const location = useLocation()
  const found = useRemoteName(address, answer)
  const link = (
    <AddressLink
      to={{ pathname: `/remote/${address}`, search: search ?? pivotSearch(location.search) }}
      address={address}
      found={found}
      tight={tight}
      className={className}
    />
  )
  if (!answer || found.source === "answer" || tight) return link
  return (
    <span className="flex min-w-0 flex-col">
      {link}
      <span className="truncate text-xs text-muted-foreground" title={`Looked up as ${answer}`}>
        {answer}
      </span>
    </span>
  )
}

/** An Exporter by its name, with its address in the tooltip (focus opens it), linking to its page. One without a name shows its address. */
export function NamedExporter({ address, className }: { address: string; className?: string }) {
  const { name } = useExporterName(address)
  const link = (
    <Link
      to={exporterPath(address)}
      aria-label={name ? `${name}, ${address}` : undefined}
      className={cn("underline-offset-4 hover:underline", !name && "font-mono text-ident", className)}
    >
      {name ?? address}
    </Link>
  )
  return name ? <Tip text={address}>{link}</Tip> : link
}

/**
 * A Data Source by its name and kind, "Network devices (Syslog)", linking to its row on the
 * Sources page. One that no longer exists is a "deleted source", numbered when `among` (the
 * IDs listed together) holds several; its ID never shows.
 */
export function NamedSource({ id, among, className }: { id: string; among?: string[]; className?: string }) {
  const { text, source, kind, loading } = useSourceName(id, among)
  if (loading) return <NamePending what="Loading" className={className} />
  if (!source) return <span className={cn(id !== flowmonSource && "text-muted-foreground", className)}>{text}</span>
  const content: ReactNode = kind ? (
    <>
      {source.name} <span className="text-muted-foreground">({kind.title})</span>
    </>
  ) : (
    source.name
  )
  return (
    <Link to={sourcesLink(source.kind, source.id)} className={cn("underline-offset-4 hover:underline", className)}>
      {content}
    </Link>
  )
}

/** An address in plain text, for a list row whose whole row is the link or button. */
export function PlainAddress({ value }: { value: string }) {
  return <span className="font-mono text-ident">{value}</span>
}

/** A Local Host's best name in plain text, else its address: NamedHost for a list row. */
export function LocalHostName({
  address,
  device,
  dnsOnly,
}: {
  address: string
  device?: { mac: string; vendor?: string; privateMac?: boolean } | null
  dnsOnly?: boolean
}) {
  const name = useLocalName(address, { device, dnsOnly }).name
  return name ? <span title={address}>{name}</span> : <PlainAddress value={address} />
}

/** A Remote IP's best name in plain text, else its address: NamedRemote for a list row. */
export function RemoteName({ address, answer }: { address: string; answer?: string }) {
  const name = useRemoteName(address, answer).name
  return name ? <span title={address}>{name}</span> : <PlainAddress value={address} />
}
