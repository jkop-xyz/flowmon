import { useQuery } from "@tanstack/react-query"
import { MoreHorizontal, Pencil, Plus, Tag } from "lucide-react"
import { useState, type ReactNode } from "react"
import { useParams } from "react-router"

import { LabelForm } from "@/components/host-label-form"
import { DetailTabs } from "@/components/detail-tabs"
import { GuardedSheet } from "@/components/guarded-sheet"
import { Link } from "@/components/link"
import { MuteButton } from "@/components/notification-mute"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Page } from "@/components/page"
import { ReverseDNS } from "@/components/reverse-dns"
import { useHostTabs } from "@/pages/host-tabs"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { createHostLabel, deleteHostLabel, type HostName } from "@/lib/api"
import { hostPath, useHostLabels, useLabelInvalidation } from "@/lib/hosts"
import { useMutes } from "@/lib/mutes"
import { useHostName } from "@/lib/names"
import { usePageSubject } from "@/hooks/use-page-subject"
import { useSaveMutation } from "@/lib/query-client"
import { devicesAtQuery } from "@/lib/queries"

export function LocalHostPage() {
  const host = useParams()["*"] ?? ""
  const name = useHostName(host)
  const subject = name?.name || host
  usePageSubject(subject)
  const tabs = useHostTabs(host, [])
  return (
    <Page subject={subject} actions={<LocalHostActions host={host} name={name} />} facts={<LocalHostFacts host={host} name={name} />}>
      <DetailTabs label={`${subject}: sections`} tabs={tabs} />
    </Page>
  )
}

/** Under a Local Host's name: its address, where the name came from, and the Device that uses it. */
function LocalHostFacts({ host, name }: { host: string; name?: HostName }) {
  const isPrefix = host.includes("/")
  let origin: ReactNode
  if (!name || name.status === "pending") {
    origin = <ReverseDNS name={name} className="h-4 w-40" />
  } else if (name.source === "label" && name.label && name.label.prefix !== host) {
    origin = (
      <span>
        Named by the Host Label on{" "}
        <Link to={hostPath(name.label.prefix)} className="font-mono underline underline-offset-4">
          {name.label.prefix}
        </Link>
      </span>
    )
  } else if (name.source === "label") {
    origin = null
  } else if (name.source === "dns") {
    origin = <span>Named by reverse DNS</span>
  } else if (isPrefix) {
    origin = <span>A prefix with no Host Label</span>
  } else {
    origin = <span>{name.status === "failed" ? "Reverse DNS didn't answer; trying again later" : "No reverse DNS name"}</span>
  }
  return (
    <>
      {name?.name && <span className="font-mono text-ident text-foreground">{host}</span>}
      {name?.source === "label" && (
        <Badge variant="secondary">
          <Tag />
          Host Label
        </Badge>
      )}
      {origin}
      {!isPrefix && <DeviceOfAddress address={host} />}
    </>
  )
}

/** A Local Host's header buttons: Unmute while messages about its address are muted, and its Host Label. */
function LocalHostActions({ host, name }: { host: string; name?: HostName }) {
  const muted = useMutes()[host]
  return (
    <>
      {muted && <MuteButton subject={host} name={name?.name || host} compact />}
      <HostLabelActions host={host} name={name} />
    </>
  )
}

/** Its Host Label, added or edited in a sheet, and Remove in the ⋯ menu. */
function HostLabelActions({ host, name }: { host: string; name?: HostName }) {
  const canLabel = useCan("labels:write")
  const [editing, setEditing] = useState(false)
  const invalidate = useLabelInvalidation()
  const own = name?.label && name.label.prefix === host ? name.label : undefined
  const labels = useHostLabels()
  const ownLabel = own && labels.data?.labels.find((l) => l.id === own.id)
  const confirm = useConfirm()
  const remove = useSaveMutation({
    mutationFn: () => deleteHostLabel(own!.id),
    onSuccess: invalidate,
  }, {
    success: `Host Label ${own?.name} removed.`,
    undo: async () => {
      await createHostLabel({ prefix: host, name: own!.name })
      invalidate()
    },
    failed: "Couldn't remove the Host Label",
  })
  if (!canLabel) return null
  const askRemove = async () => {
    const ok = await confirm({
      title: `Remove the Host Label ${own!.name}?`,
      body: <p>{host} loses the name {own!.name}. Add the label again to bring it back.</p>,
      confirmLabel: "Remove label",
      destructive: true,
    })
    if (ok) remove.mutate()
  }
  return (
    <>
      <Button size="sm" variant="outline" onClick={() => setEditing(true)} disabled={!!own && !ownLabel}>
        {own ? <Pencil /> : <Plus />}
        {own ? "Edit label" : "Add label"}
      </Button>
      {own && (
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <Button variant="ghost" size="icon-sm" aria-label="Local Host actions">
              <MoreHorizontal />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem disabled={remove.isPending} onSelect={() => void askRemove()}>
              Remove the Host Label
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      )}
      <GuardedSheet thing="Host Label" open={editing} onClose={() => setEditing(false)}>
        <SheetContent>
          <SheetHeader>
            <SheetTitle>{own ? "Edit the Host Label" : "Add a Host Label"}</SheetTitle>
            <SheetDescription>A Host Label names an address or a prefix. It wins over reverse DNS.</SheetDescription>
          </SheetHeader>
          <div className="px-4">
            <LabelForm label={ownLabel} prefix={host} onDone={() => setEditing(false)} />
          </div>
        </SheetContent>
      </GuardedSheet>
    </>
  )
}

/** On a single address's page: the Device that uses it, if Flowmon knows one. */
function DeviceOfAddress({ address }: { address: string }) {
  const query = useQuery(devicesAtQuery(address))
  const d = query.data?.devices[0]
  if (!d) return null
  return (
    <span className="text-sm">
      Device:{" "}
      <Link to={`/devices/${d.mac}`} className="font-mono text-ident underline underline-offset-4">
        {d.mac}
      </Link>
      {d.vendor && <span className="text-muted-foreground"> · {d.vendor}</span>}
      {query.data && query.data.devices.length > 1 && (
        <span className="text-muted-foreground"> · {query.data.devices.length - 1} more used it before</span>
      )}
    </span>
  )
}
