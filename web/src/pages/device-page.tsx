import { useQuery, useQueryClient } from "@tanstack/react-query"
import { MoreHorizontal, Pencil, Plus, X } from "lucide-react"
import { useState, type FormEvent } from "react"
import { Link, useLocation, useParams } from "react-router"

import { InfoHint } from "@/components/info-hint"
import { AuditHistoryLink } from "@/components/audit-log-card"
import { DetailTabs, type DetailTab } from "@/components/detail-tabs"
import { GuardedSheet } from "@/components/guarded-sheet"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { logCountLabel, useDeviceLogCount } from "@/lib/log-counts"
import { LocalHostName, NamedHost, PlainAddress } from "@/components/named"
import { ResponsiveTable } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { useDraft } from "@/hooks/use-draft"
import { DeviceLogsCard } from "@/components/log-link-cards"
import { MuteButton } from "@/components/notification-mute"
import { Field, FormActions, FormError, Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { useHostTabs } from "@/pages/host-tabs"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { fetchDevice, fetchFirstSeen, setDeviceLabel, mergeDevice, splitDevice, type Device, type FirstSeen } from "@/lib/api"
import { countryName } from "@/lib/countries"
import { formatNumber } from "@/lib/format"
import { hostPath } from "@/lib/hosts"
import { deviceLabelsKey, useDeviceLabels } from "@/lib/devices"
import { useLocalName } from "@/lib/names"
import { usePageSubject } from "@/hooks/use-page-subject"
import { pivotSearch } from "@/lib/tabs"
import { useSaveMutation } from "@/lib/query-client"

/** A Device: everything its addresses did, together. Rare forms (Merge MAC) open from its ⋯ menu. */
export function DevicePage() {
  const mac = (useParams().mac ?? "").toLowerCase()
  const device = useQuery({ queryKey: ["device", mac], queryFn: ({ signal }) => fetchDevice(mac, signal), refetchInterval: 60_000 })
  const label = useDeviceLabels()[mac]
  const current = device.data?.addresses[0]?.address
  const name = useLocalName(current ?? "", { device: null }).name
  const title = label ?? name ?? (device.data?.vendor ? `${device.data.vendor} device` : mac)
  usePageSubject(title)
  const canLabel = useCan("labels:write")
  const [sheet, setSheet] = useState<"name" | "merge">()
  const firstSeen = useQuery({ queryKey: ["device-first-seen", mac], queryFn: ({ signal }) => fetchFirstSeen(mac, signal), refetchInterval: 60_000 })
  const logs = useDeviceLogCount(mac)
  const deviceTabs: DetailTab[] = []
  if (logs) {
    deviceTabs.push({ id: "log-lines", label: "Log lines", count: logCountLabel(logs), content: <DeviceLogsCard mac={mac} /> })
  }
  deviceTabs.push({
    id: "first-seen",
    label: "First seen",
    count: firstSeen.data ? formatNumber(firstSeen.data.items.length) : undefined,
    content: <FirstSeenCard query={firstSeen} />,
  })
  const tabs = useHostTabs(`device:${mac}`, deviceTabs, <DeviceAddressesCard mac={mac} query={device} named={!label && !!name} />)
  return (
    <Page
      subject={title}
      actions={device.data && <DeviceActions device={device.data} mac={mac} title={title} label={label} open={setSheet} />}
      facts={<DeviceFacts mac={mac} query={device} openMerged={() => setSheet("merge")} />}
    >
      <DetailTabs label={`${title}: sections`} tabs={tabs} />
      <GuardedSheet thing="Device name" open={sheet === "name"} onClose={() => setSheet(undefined)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>{label ? "Rename" : "Name"} {title}</SheetTitle>
            <SheetDescription>The name follows the Device to every address it uses.</SheetDescription>
          </SheetHeader>
          <div className="px-4">
            <DeviceLabelForm mac={mac} label={label} onDone={() => setSheet(undefined)} />
          </div>
        </SheetContent>
      </GuardedSheet>
      <GuardedSheet thing="merge" open={sheet === "merge"} onClose={() => setSheet(undefined)}>
        <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
          <SheetHeader>
            <SheetTitle>{canLabel ? `Merge MAC addresses into ${title}` : `MAC addresses counted as ${title}`}</SheetTitle>
            <SheetDescription>For one device that shows up under several MACs: Private Addresses rotate.</SheetDescription>
          </SheetHeader>
          <div className="px-4">
            <MergedMACs mac={mac} merged={device.data?.merged ?? []} now={device.dataUpdatedAt} />
          </div>
        </SheetContent>
      </GuardedSheet>
    </Page>
  )
}

type DeviceQuery = { data?: Device; isPending: boolean; isError: boolean; error: Error | null; dataUpdatedAt: number }

/** Under a Device's name: its current address, MAC, maker, and when its addresses were first and last seen. */
function DeviceFacts({ mac, query, openMerged }: { mac: string; query: DeviceQuery; openMerged: () => void }) {
  const { search } = useLocation()
  const d = query.data
  const addresses = d?.addresses ?? []
  const first = addresses.map((a) => a.firstSeen).sort()[0]
  const last = addresses.map((a) => a.lastSeen).sort().at(-1)
  const merged = d?.merged?.length ?? 0
  return (
    <>
      {addresses[0] && (
        <Link to={{ pathname: hostPath(addresses[0].address), search }} className="font-mono text-ident text-foreground underline-offset-4 hover:underline">
          {addresses[0].address}
        </Link>
      )}
      <span className="font-mono text-ident">{mac}</span>
      {d?.vendor && <span>{d.vendor}</span>}
      {d?.privateMac && (
        <Badge variant="outline" title="A randomized MAC address: it may change, so this Device may show up again under another one">
          Private address
        </Badge>
      )}
      {d?.router && <Badge variant="outline">Router</Badge>}
      {first && (
        <span>
          First seen <TimeAgo iso={first} now={query.dataUpdatedAt} />
        </span>
      )}
      {last && (
        <span>
          Last seen <TimeAgo iso={last} now={query.dataUpdatedAt} />
        </span>
      )}
      {merged > 0 && (
        <button type="button" onClick={openMerged} className="underline underline-offset-4 hover:text-foreground">
          {merged === 1 ? "1 more MAC counts as it" : `${merged} more MACs count as it`}
        </button>
      )}
    </>
  )
}

/**
 * A Device's header buttons: Name it, Mute and History, each for who may use it. The ⋯ menu holds
 * Merge MAC, done once per rotating address; it is left out for anyone who can't merge.
 */
function DeviceActions({
  device,
  mac,
  title,
  label,
  open,
}: {
  device: Device
  mac: string
  title: string
  label?: string
  open: (sheet: "name" | "merge") => void
}) {
  const canLabel = useCan("labels:write")
  const owned = !device.router
  return (
    <>
      {owned && canLabel && (
        <Button size="sm" variant="outline" onClick={() => open("name")}>
          {label ? <Pencil /> : <Plus />}
          {label ? "Rename" : "Name it"}
        </Button>
      )}
      {owned && <MuteButton subject={mac} name={title} compact />}
      <AuditHistoryLink filter={{ target: mac }} />
      {owned && canLabel && !device.mergedInto && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label="Device actions">
              <MoreHorizontal />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem onSelect={() => open("merge")}>Merge MAC addresses</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
    </>
  )
}

/** Every address the Device used, where the network saw it, and what its name comes from. */
function DeviceAddressesCard({ mac, query, named }: { mac: string; query: DeviceQuery; named: boolean }) {
  const { search } = useLocation()
  const addresses = query.data?.addresses ?? []
  const current = addresses[0]?.address
  return (
    <Card>
      <CardHeader>
        <CardTitle>Addresses it used</CardTitle>
        <CardDescription>Newest first, with when each was first and last seen.</CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        {query.isPending ? (
          <SectionSkeleton rows={2} />
        ) : query.isError ? (
          <QueryError title={`Couldn't load ${mac}`} error={query.error!} />
        ) : query.data!.router ? (
          <p className="text-sm text-muted-foreground">
            This MAC address is a router's: Flows are never counted for it, but for the hosts behind it.
          </p>
        ) : addresses.length === 0 ? (
          <p className="text-sm text-muted-foreground">No addresses known for this Device yet.</p>
        ) : (
          <ResponsiveTable
            label="Addresses"
            rows={addresses}
            rowKey={(a) => a.address}
            listRow={(a) => ({
              title: <LocalHostName address={a.address} device={null} />,
              value: <TimeAgo iso={a.lastSeen} now={query.dataUpdatedAt} />,
              detail: (
                <>
                  <PlainAddress value={a.address} /> · first seen <TimeAgo iso={a.firstSeen} now={query.dataUpdatedAt} />
                </>
              ),
              to: hostPath(a.address) + pivotSearch(search),
            })}
            head={
              <TableRow>
                <TableHead>Address</TableHead>
                <TableHead>First seen</TableHead>
                <TableHead>Last seen</TableHead>
              </TableRow>
            }
          >
            {addresses.map((a) => (
              <TableRow key={a.address}>
                <TableCell className="max-w-72">
                  <NamedHost address={a.address} device={null} />
                </TableCell>
                <TableCell>
                  <TimeAgo iso={a.firstSeen} now={query.dataUpdatedAt} />
                </TableCell>
                <TableCell>
                  <TimeAgo iso={a.lastSeen} now={query.dataUpdatedAt} />
                </TableCell>
              </TableRow>
            ))}
          </ResponsiveTable>
        )}
        {query.data?.neighbors && query.data.neighbors.length > 0 && (
          <div className="flex flex-col gap-1 text-sm">
            <span className="font-medium">Seen on the network</span>
            {query.data.neighbors.map((n) => (
              <span key={`${n.source}/${n.address}`} className="text-muted-foreground">
                In the neighbor table of{" "}
                <Link to={{ pathname: `/snmp/${encodeURIComponent(n.source)}`, search }} className="text-foreground underline underline-offset-4">
                  {n.sourceName ?? n.source}
                </Link>
                {n.interface && (
                  <>
                    {" "}on <span className="font-mono text-ident text-foreground">{n.interface}</span>
                  </>
                )}{" "}
                as <span className="font-mono text-ident text-foreground">{n.address}</span>, last{" "}
                <TimeAgo iso={n.lastSeen} now={query.dataUpdatedAt} />.
              </span>
            ))}
          </div>
        )}
        {query.data?.mergedInto && (
          <p className="text-sm">
            This MAC address now counts as the Device{" "}
            <Link to={{ pathname: `/devices/${query.data.mergedInto}`, search }} className="font-mono underline underline-offset-4">
              {query.data.mergedInto}
            </Link>
            .
          </p>
        )}
        {named && current && (
          <p className="text-xs text-muted-foreground">
            Named after its current address,{" "}
            <Link to={{ pathname: hostPath(current), search }} className="font-mono underline underline-offset-4">
              {current}
            </Link>
            .
          </p>
        )}
      </CardContent>
    </Card>
  )
}

const firstSeenKinds: Record<FirstSeen["dimension"], string> = {
  asn: "ASN Owner",
  country: "Country",
  domain: "Registrable Domain",
  inbound_port: "Inbound Service Port",
}

const firstSeenCollapsed = 10

function firstSeenName(it: FirstSeen) {
  switch (it.dimension) {
    case "asn":
      return `AS${it.value}${it.owner ? ` ${it.owner}` : ""}`
    case "country":
      return `${countryName(it.value)} (${it.value})`
    default:
      return it.value
  }
}

/** What the Device did for the first time: new ASN Owners, countries, domains and inbound ports. */
function FirstSeenCard({ query }: { query: { data?: { items: FirstSeen[] }; isPending: boolean; isError: boolean; error: Error | null; dataUpdatedAt: number } }) {
  const [all, setAll] = useState(false)
  const items = query.data?.items ?? []
  const shown = all ? items : items.slice(0, firstSeenCollapsed)
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-1.5">
          First seen
          <InfoHint title="First seen">
            The first time this Device talked to an ASN Owner or country, used a Registrable Domain, or received traffic on a
            Service Port. Flowmon notices these a few minutes after they happen.
          </InfoHint>
        </CardTitle>
        <CardDescription>What this Device did for the first time, newest first.</CardDescription>
      </CardHeader>
      <CardContent>
        {query.isPending ? (
          <SectionSkeleton rows={3} />
        ) : query.isError ? (
          <QueryError title="Couldn't load what it did first" error={query.error!} />
        ) : items.length === 0 ? (
          <p className="text-sm text-muted-foreground">Nothing recorded yet.</p>
        ) : (
          <div className="flex flex-col gap-3">
            <ResponsiveTable
              label="First seen"
              rows={shown}
              rowKey={(it) => `${it.dimension}/${it.value}`}
              listRow={(it) => ({
                title: firstSeenName(it),
                value: <TimeAgo iso={it.firstSeen} now={query.dataUpdatedAt} />,
                detail: (
                  <>
                    {firstSeenKinds[it.dimension]} · last <TimeAgo iso={it.lastSeen} now={query.dataUpdatedAt} />
                  </>
                ),
              })}
              head={
                <TableRow>
                  <TableHead>What</TableHead>
                  <TableHead>First seen</TableHead>
                  <TableHead>Last seen</TableHead>
                </TableRow>
              }
            >
              {shown.map((it) => (
                <TableRow key={`${it.dimension}/${it.value}`}>
                  <TableCell>
                    <div className="flex min-w-0 items-baseline gap-2">
                      <span className="w-40 shrink-0 text-xs text-muted-foreground">{firstSeenKinds[it.dimension]}</span>
                      <span className="truncate font-medium">{firstSeenName(it)}</span>
                    </div>
                  </TableCell>
                  <TableCell className="whitespace-nowrap">
                    <TimeAgo iso={it.firstSeen} now={query.dataUpdatedAt} />
                  </TableCell>
                  <TableCell className="whitespace-nowrap">
                    <TimeAgo iso={it.lastSeen} now={query.dataUpdatedAt} />
                  </TableCell>
                </TableRow>
              ))}
            </ResponsiveTable>
            {items.length > firstSeenCollapsed && (
              <Button type="button" size="sm" variant="ghost" className="self-start" onClick={() => setAll(!all)}>
                {all ? "Show fewer" : `Show all ${items.length}`}
              </Button>
            )}
          </div>
        )}
      </CardContent>
    </Card>
  )
}

/** Names a Device, or removes its name. The name is kept in the App Store, by MAC. */
function DeviceLabelForm({ mac, label, onDone }: { mac: string; label?: string; onDone: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(label ?? "")
  const cancel = useDraft({ name })
  const save = useSaveMutation({
    mutationFn: (next: string) => setDeviceLabel(mac, next),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: deviceLabelsKey })
      onDone()
    },
  }, {
    success: (next) => (next ? "Device name saved." : "Device name removed."),
    undo: async () => {
      await setDeviceLabel(mac, label ?? "")
      void queryClient.invalidateQueries({ queryKey: deviceLabelsKey })
    },
    failed: "Couldn't save the Device name",
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate(name.trim())
  }
  return (
    <form noValidate onSubmit={submit} className="flex flex-col gap-3">
      <Field id={`device-name-${mac}`} label="Name" hint="Shown instead of its address's name or vendor, at every address it uses.">
        <Input
          id={`device-name-${mac}`}
          value={name}
          onChange={(e) => setName(e.target.value)}
          maxLength={64}
          placeholder="e.g. Living room TV"
          autoFocus
        />
      </Field>
      <FormError error={save.error} />
      <FormActions>
        {label && (
          <Button type="button" variant="ghost" className="mr-auto" disabled={save.isPending} onClick={() => save.mutate("")}>
            <X />
            Remove name
          </Button>
        )}
        <Button type="button" variant="ghost" onClick={cancel}>
          Cancel
        </Button>
        <Button type="submit" disabled={save.isPending || !name.trim()}>
          Save
        </Button>
      </FormActions>
    </form>
  )
}

/**
 * The MAC addresses counted as this Device, with Undo, and a form to merge another one in:
 * Private Addresses rotate, so one device can show up under several.
 */
function MergedMACs({ mac, merged, now }: { mac: string; merged: NonNullable<Device["merged"]>; now: number }) {
  const canLabel = useCan("labels:write")
  const queryClient = useQueryClient()
  const [other, setOther] = useState("")
  useDraft({ other })
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ["device"] })
    void queryClient.invalidateQueries({ queryKey: ["top"] })
  }
  const merge = useSaveMutation({
    mutationFn: () => mergeDevice(other.trim().toLowerCase(), mac),
    onSuccess: () => {
      setOther("")
      refresh()
    },
  }, {
    success: "MAC address merged into this Device.",
    undo: async () => {
      await splitDevice(other.trim().toLowerCase())
      refresh()
    },
    failed: "Couldn't merge the MAC address",
  })
  const split = useSaveMutation({
    mutationFn: (m: string) => splitDevice(m),
    onSuccess: refresh,
  }, { success: "MAC address split off.", failed: "Couldn't split the MAC address" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    merge.mutate()
  }
  const opens = useOpenRows()
  return (
    <div className="flex flex-col gap-3">
      {merged.length > 0 && (
        <ResponsiveTable
          label="Also counted as this Device"
          rows={merged}
          rowKey={(m) => m.mac}
          listRow={(m) => ({
            title: <span className="font-mono text-ident">{m.mac}</span>,
            value: <TimeAgo iso={m.mergedAt} now={now} />,
            detail: mergeReason(m.reason),
            ...opens(
              m.mac,
              canLabel && (
                <Button size="sm" variant="outline" disabled={split.isPending} onClick={() => split.mutate(m.mac)}>
                  Undo the merge
                </Button>
              ),
            ),
          })}
          head={
            <TableRow>
              <TableHead>Also counted as this Device</TableHead>
              <TableHead>Why</TableHead>
              <TableHead>Since</TableHead>
              <TableHead><span className="sr-only">Actions</span></TableHead>
            </TableRow>
          }
        >
          {merged.map((m) => (
            <TableRow key={m.mac}>
              <TableCell className="font-mono text-ident">{m.mac}</TableCell>
              <TableCell className="text-sm">
                {mergeReason(m.reason)}
              </TableCell>
              <TableCell>
                <TimeAgo iso={m.mergedAt} now={now} />
              </TableCell>
              <TableCell className="text-right">
                {canLabel && (
                  <Button size="sm" variant="ghost" disabled={split.isPending} onClick={() => split.mutate(m.mac)}>
                    Undo
                  </Button>
                )}
              </TableCell>
            </TableRow>
          ))}
        </ResponsiveTable>
      )}
      {canLabel && (
        <form noValidate onSubmit={submit} className="flex flex-wrap items-end gap-2">
          <Field id={`merge-${mac}`} label="Merge another MAC address into this Device">
            <Input
              id={`merge-${mac}`}
              value={other}
              onChange={(e) => setOther(e.target.value)}
              placeholder="aa:bb:cc:dd:ee:ff"
              className="w-56 font-mono"
            />
          </Field>
          <Button type="submit" size="sm" variant="outline" disabled={merge.isPending || !other.trim()}>
            Merge
          </Button>
        </form>
      )}
      <p className="-mt-1 text-xs text-muted-foreground">For one device that shows up under several MACs: Private Addresses rotate.</p>
      <FormError error={merge.error ?? split.error} />
    </div>
  )
}

/** Why another MAC address counts as this Device. */
function mergeReason(reason: string) {
  return reason === "auto" ? "A new Private Address with the same name, after this one went quiet" : "Merged by hand"
}
