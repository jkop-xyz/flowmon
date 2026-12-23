import type { ReactNode } from "react"
import { type To } from "react-router"

import { Link } from "@/components/link"
import { useRowLink } from "@/components/row-link"

import { Badge } from "@/components/ui/badge"
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from "@/components/ui/tooltip"
import { exporterPath } from "@/lib/anchors"
import { localHostPath } from "@/lib/hosts"
import { flowmonSource } from "@/lib/logs"
import {
  shownName,
  useExporterName,
  useLocalName,
  useRemoteName,
  useSharedName,
  useSourceName,
  type AddressName,
  type ShownName,
} from "@/lib/names"
import { sourcesLink } from "@/lib/sources"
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

/** The lead and the quieter second part of a shown name, inline, so a truncating parent cuts both. */
function NameParts({ shown }: { shown: ShownName }) {
  const lead = shown.leadIsAddress ? <span className="font-mono text-ident">{shown.lead}</span> : shown.lead
  if (!shown.second) return lead
  return (
    <>
      {lead}{" "}
      <span className={cn("font-normal text-muted-foreground", !shown.leadIsAddress && "font-mono text-ident")}>{shown.second}</span>
    </>
  )
}

/**
 * An address as a link: its name with the address under it in a quieter style, or, `tight`,
 * on one line, the name alone with the address in its tooltip (which keyboard focus opens).
 * A vendor's guess never leads: the address does. A tight name that another address on screen
 * also shows keeps its address beside it. The accessible name holds both.
 */
function AddressLink({
  to,
  address,
  port,
  found,
  detail,
  tight,
  className,
}: {
  to: To
  address: string
  /** Shown with the address, "192.0.2.5 port 443". */
  port?: number
  found: AddressName
  /** Said after the address: "3 addresses". */
  detail?: string
  tight?: boolean
  className?: string
}) {
  const at = port ? `${address} port ${port}` : address
  const addressLine = detail ? `${at} · ${detail}` : at
  const guess = found.source === "vendor" ? found.name : undefined
  const name = guess ? undefined : found.name
  const shared = useSharedName(name, address)
  const label = name ? `${name}, ${addressLine}` : guess ? `${addressLine}, ${guess}` : undefined
  if (tight) {
    const shown = shownName(found, at, shared)
    const link = (
      <Link
        to={to}
        aria-label={label}
        className={cn("block truncate underline-offset-4 hover:underline", !found.name && "font-mono text-ident", className)}
      >
        {found.name ? <NameParts shown={shown} /> : at}
      </Link>
    )
    return found.name ? <Tip text={name ? `${name} · ${addressLine}` : `${addressLine} · ${guess}`}>{link}</Tip> : link
  }
  return (
    <Link to={to} aria-label={label} className={cn("flex min-w-0 flex-col underline-offset-4 hover:underline", className)}>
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
          <span className="truncate font-mono text-ident" title={found.device ? `${at} · ${found.device.mac}` : at}>
            {at}
          </span>
          {(guess || detail) && <span className="truncate text-xs text-muted-foreground">{[guess, detail].filter(Boolean).join(" · ")}</span>}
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
  port,
  device,
  dnsOnly,
  exporterHost,
  addresses,
  detail,
  tight,
  search,
  className,
}: {
  address: string
  /** The port of a Flow's end, shown with the address. */
  port?: number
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
  /** What else to say after the address, such as what tells two rows with the same one apart. */
  detail?: string
  tight?: boolean
  /** The query its link names, such as a chart's window; the page's time range and Exporter by default. */
  search?: string
  className?: string
}) {
  const found = useLocalName(address, { device, dnsOnly })
  const row = useRowLink()
  if (row === "plain") return <LocalHostName address={address} device={device} dnsOnly={dnsOnly} />
  const mac = found.device?.mac
  return (
    <span className={cn("flex min-w-0 items-center gap-2", className)}>
      <AddressLink
        to={row?.to ?? { pathname: localHostPath(address, mac), search }}
        address={address}
        port={port}
        found={found}
        detail={[addressCount(addresses), detail].filter(Boolean).join(" · ") || undefined}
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
  port,
  answer,
  tight,
  search,
  className,
}: {
  address: string
  /** The port of a Flow's end, shown with the address. */
  port?: number
  answer?: string
  tight?: boolean
  search?: string
  className?: string
}) {
  const found = useRemoteName(address, answer)
  const row = useRowLink()
  if (row === "plain") return <RemoteName address={address} answer={answer} />
  const link = (
    <AddressLink
      to={row?.to ?? { pathname: `/remote/${address}`, search }}
      address={address}
      port={port}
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
  if (useRowLink() === "plain") return <span className={cn(!name && "font-mono text-ident", className)}>{name ?? address}</span>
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
 * IDs listed together) holds several; its ID never shows. `short` leaves the kind to the tooltip.
 */
export function NamedSource({ id, among, short, className }: { id: string; among?: string[]; short?: boolean; className?: string }) {
  const { text, source, kind, loading } = useSourceName(id, among)
  const plain = useRowLink() === "plain"
  if (loading) return <NamePending what="Loading" className={className} />
  if (id === flowmonSource && !plain) {
    return (
      <Link to="/settings/diagnostics" className={cn("underline-offset-4 hover:underline", className)}>
        Flowmon <span className="text-muted-foreground">(internal)</span>
      </Link>
    )
  }
  if (!source || plain) return <span className={cn(!source && id !== flowmonSource && "text-muted-foreground", className)}>{text}</span>
  const content: ReactNode = kind && !short ? (
    <>
      {source.name} <span className="text-muted-foreground">({kind.title})</span>
    </>
  ) : (
    source.name
  )
  return (
    <Link to={sourcesLink(source.kind, source.id)} title={short ? text : undefined} className={cn("underline-offset-4 hover:underline", className)}>
      {content}
    </Link>
  )
}

/** An address in plain text, for a list row whose whole row is the link or button. */
export function PlainAddress({ value }: { value: string }) {
  return <span className="font-mono text-ident">{value}</span>
}

/**
 * A name with its address beside it, quieter; a vendor's guess goes after the address. For a
 * list whose rows often share a name, such as a vendor's.
 */
export function NameWithAddress({
  address,
  found,
  className,
}: {
  address: string
  found: Pick<AddressName, "name" | "source">
  className?: string
}) {
  const shown = shownName({ ...found, pending: false }, address, true)
  return (
    <span className={cn("block min-w-0 truncate", className)}>
      <NameParts shown={shown} />
    </span>
  )
}

/**
 * A best name in plain text, for a list row whose whole row is the link or button: the name
 * alone with the address in its title, or the address first when the name is a vendor's guess,
 * and both when another address on screen shows the same name.
 */
function PlainName({ address, found }: { address: string; found: AddressName }) {
  const guess = found.source === "vendor"
  const shared = useSharedName(guess ? undefined : found.name, address)
  if (!found.name) return <PlainAddress value={address} />
  if (!guess && !shared) return <span title={address}>{found.name}</span>
  return (
    <span title={`${address} · ${found.name}`}>
      <NameParts shown={shownName(found, address, shared)} />
    </span>
  )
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
  return <PlainName address={address} found={useLocalName(address, { device, dnsOnly })} />
}

/** A Remote IP's best name in plain text, else its address: NamedRemote for a list row. */
export function RemoteName({ address, answer }: { address: string; answer?: string }) {
  return <PlainName address={address} found={useRemoteName(address, answer)} />
}

/** A title cell's text that links to its row's `to` on a desktop, and is text in a phone's row. */
export function RowTitleLink({ className, title, children }: { className?: string; title?: string; children: ReactNode }) {
  const link = useRowLink()
  if (typeof link !== "object") {
    return (
      <span className={className} title={title}>
        {children}
      </span>
    )
  }
  return (
    <Link to={link.to} className={`underline-offset-4 hover:underline ${className ?? ""}`} title={title}>
      {children}
    </Link>
  )
}
