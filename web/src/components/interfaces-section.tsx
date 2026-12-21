import { useQuery, useQueryClient } from "@tanstack/react-query"
import { AlertTriangle, History, RefreshCw } from "lucide-react"
import { Fragment, useEffect, useRef, useState } from "react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { ClassificationModeField } from "@/components/classification-mode-field"
import {
  Field,
  FormActions,
  FormError,
  QueryError,
  Section,
  SectionHeading,
  SectionSkeleton,
  TimeAgo,
} from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ResponsiveTable, type ListRow } from "@/components/responsive-table"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import {
  fetchInterfaces,
  setClassification,
  setInterfaceName,
  startReprocess,
  type ClassificationMode,
  type InterfaceRole,
  type InterfacesResponse,
  type InterfaceView,
} from "@/lib/api"
import { roleHelp, snmpAndRoles } from "@/lib/classification-help"
import { formatBytes, formatDateTime, formatNumber } from "@/lib/format"
import { useSaveMutation } from "@/lib/query-client"

const NO_ROLE = "__none__"

/**
 * Interfaces, Interface Roles and the Classification Mode of an approved Exporter. In `setup` the
 * suggested WAN Interface is already picked, a box shows what the picked roles would sort, and
 * saving is the step's way on.
 */
export function InterfacesSection({
  address,
  setup = false,
  lastPacket,
  onSkip,
}: {
  address: string
  setup?: boolean
  /** When the Exporter last sent anything, if it has. */
  lastPacket?: string
  /** Leaves setup without Interfaces, when no Flows arrive. */
  onSkip?: () => void
}) {
  const query = useQuery({
    queryKey: ["interfaces", address],
    queryFn: ({ signal }) => fetchInterfaces(address, signal),
    refetchInterval: (q) => (q.state.data?.reprocess.running ? 2_000 : setup ? 5_000 : 15_000),
  })
  if (query.isPending) {
    return (
      <Section>
        <SectionHeading title="Interfaces" />
        <SectionSkeleton />
      </Section>
    )
  }
  if (query.isError) {
    return (
      <Section>
        <SectionHeading title="Interfaces" />
        <QueryError title="Couldn't load Interfaces" error={query.error} />
      </Section>
    )
  }
  // Remount the editor when the saved state changes, so drafts start from it.
  const key = `${query.data.classificationMode}|${query.data.interfaces.map((i) => `${i.index}:${i.role}`).join(",")}`
  return <InterfacesEditor
      key={key}
      address={address}
      data={query.data}
      now={query.dataUpdatedAt}
      setup={setup}
      lastPacket={lastPacket}
      onSkip={onSkip}
    />
}

/** How long setup waits for the first Flows before it says the router may not be exporting. */
export const flowsTimeoutMs = 60_000

/** After a minute with no Flows: when the last packet came, where to look, and the way on without Interfaces. */
function NoFlowsYet({ lastPacket, now, onSkip }: { lastPacket?: string; now: number; onSkip?: () => void }) {
  const [late, setLate] = useState(false)
  useEffect(() => {
    const timer = setTimeout(() => setLate(true), flowsTimeoutMs)
    return () => clearTimeout(timer)
  }, [])
  if (!late) return null
  return (
    <Alert variant="warning">
      <AlertTriangle />
      <AlertTitle>No Flows yet</AlertTitle>
      <AlertDescription className="flex flex-col gap-2">
        <span>
          {lastPacket ? (
            <>
              Last packet <TimeAgo iso={lastPacket} now={now} />.
            </>
          ) : (
            "No packets yet."
          )}{" "}
          Check that the router's flow export is on and points at this collector. Templates and SNMP are on the page
          once you skip.
        </span>
        {onSkip && (
          <div>
            <Button size="sm" variant="outline" onClick={onSkip}>
              Skip for now
            </Button>
          </div>
        )}
      </AlertDescription>
    </Alert>
  )
}

/** The Interface Role each number holds, starting from the saved ones. In setup an unmarked WAN starts as the suggested Interface. */
function startingRoles(data: InterfacesResponse, setup: boolean): Record<number, InterfaceRole> {
  const roles = Object.fromEntries(data.interfaces.map((i) => [i.index, i.role]))
  const suggested = data.interfaces.find((i) => i.suggestedWan)
  if (setup && suggested && !data.interfaces.some((i) => i.role === "wan") && !suggested.role) roles[suggested.index] = "wan"
  return roles
}

function InterfacesEditor({
  address,
  data,
  now,
  setup,
  lastPacket,
  onSkip,
}: {
  address: string
  data: InterfacesResponse
  now: number
  setup: boolean
  lastPacket?: string
  onSkip?: () => void
}) {
  const queryClient = useQueryClient()
  const [mode, setMode] = useState<ClassificationMode>(data.classificationMode)
  const [roles, setRoles] = useState(() => startingRoles(data, setup))
  const refresh = (next: InterfacesResponse) => queryClient.setQueryData(["interfaces", address], next)

  const save = useSaveMutation({
    mutationFn: () => setClassification(address, mode, roles),
    onSuccess: (next) => {
      refresh(next)
    },
  }, { success: setup ? "WAN saved." : "Interface classification saved.", failed: "Couldn't save the classification" })
  const reprocess = useSaveMutation({
    mutationFn: () => startReprocess(address),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["interfaces", address] }),
  }, { success: "Reprocessing started.", failed: "Couldn't start reprocessing" })

  const dirty = mode !== data.classificationMode || data.interfaces.some((i) => (roles[i.index] ?? "") !== i.role)
  const hasWAN = Object.values(roles).includes("wan")
  const rp = data.reprocess
  const thisJob = rp.exporter === address

  return (
    <Section>
      <SectionHeading
        title="Interfaces"
        aside="Flows counted since Flowmon started. Interface 0 is the Exporter itself."
      />
      {setup && (
        <p className="text-sm text-muted-foreground">
          Mark the Interface that faces the internet as WAN. Flows that cross it are inbound or outbound; the rest stay
          inside. A name is optional, and you can add one any time.
        </p>
      )}

      {data.changes.length > 0 && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>Interface mappings changed</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {data.changes.map((c, i) => (
                <li key={i}>
                  {c.conflict
                    ? `The Exporter reports interface ${c.index} as "${c.newName}" (${c.source}), but you named it "${c.oldName}".`
                    : `Interface ${c.index} changed from "${c.oldName}" to "${c.newName}" (${c.source}).`}{" "}
                  <span className="text-muted-foreground">
                    (<TimeAgo iso={c.at} now={now} />)
                  </span>
                </li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}

      {!data.hasInterfaceNumbers ? (
        <>
          <p className="text-sm text-muted-foreground">
            {setup
              ? "Waiting for the first Flows: the Interfaces are listed as they show up in them."
              : "This Exporter's Flows carry no interface numbers, so it can only be classified by address."}
          </p>
          {setup && <NoFlowsYet lastPacket={lastPacket} now={now} onSkip={onSkip} />}
        </>
      ) : (
        <ResponsiveTable
          label="Interfaces"
          rows={data.interfaces}
          rowKey={(i) => String(i.index)}
          listRow={(i) =>
            interfaceListRow({
              address,
              iface: i,
              role: roles[i.index] ?? "",
              onRole: (role) => setRoles({ ...roles, [i.index]: role }),
              onSaved: refresh,
            })
          }
          head={
            <TableRow>
              <TableHead className="w-12">#</TableHead>
              <TableHead>Name</TableHead>
              <TableHead className="w-36">Interface Role</TableHead>
              <TableHead className="text-right">Flows in</TableHead>
              <TableHead className="text-right">Flows out</TableHead>
            </TableRow>
          }
        >
          {data.interfaces.map((i) => (
            <InterfaceRow
              key={i.index}
              address={address}
              iface={i}
              role={roles[i.index] ?? ""}
              onRole={(role) => setRoles({ ...roles, [i.index]: role })}
              onSaved={refresh}
            />
          ))}
        </ResponsiveTable>
      )}
      {data.hasInterfaceNumbers && <RoleKey />}
      {setup && <WanTraffic interfaces={data.interfaces} roles={roles} />}

      {!setup && (
        <Field label="Classification" hint="Applies to Flows from now on.">
          <ClassificationModeField
            idPrefix={`interfaces-${address}`}
            value={mode}
            onChange={setMode}
            interfaceAvailable={data.hasInterfaceNumbers}
          />
        </Field>
      )}
      {mode === "interface" && !hasWAN && (
        <p className="text-sm text-muted-foreground">
          Mark at least one WAN Interface. Flows crossing interfaces without a role are still classified by address.
        </p>
      )}
      <FormError error={save.error} />
      <FormActions>
        <Button size="sm" disabled={!dirty || (setup && !hasWAN) || save.isPending} onClick={() => save.mutate()}>
          {save.isPending ? "Saving…" : setup ? "Save and continue" : "Save classification"}
        </Button>
      </FormActions>

      {!setup && (
        <Alert>
          <History />
          <AlertTitle>
            {thisJob && rp.running
              ? `Reprocessing… ${rp.daysDone} day${rp.daysDone === 1 ? "" : "s"} done`
              : thisJob && rp.finishedAt
                ? rp.error
                  ? "Reprocessing failed"
                  : `Reprocessed ${formatNumber(rp.flows)} Flows`
                : "Reprocess stored Flows?"}
          </AlertTitle>
          <AlertDescription className="flex flex-col gap-2">
            {thisJob && rp.error ? (
              <span>{rp.error}</span>
            ) : thisJob && rp.finishedAt && !rp.running ? (
              <span>
                Flows and Rollups since {formatDateTime(rp.from ?? data.reprocessFrom)} now use the current
                classification. Older history is unchanged; charts mark the change.
              </span>
            ) : (
              <span>
                The new classification applies from now on. Flowmon can also re-classify the raw Flows it still has
                (since {formatDateTime(data.reprocessFrom)}), using the interface names that were valid at the time, and
                rebuild their Rollups. Older history stays as it was.
              </span>
            )}
            {!rp.running && (
              <div>
                <Button size="sm" variant="outline" disabled={reprocess.isPending} onClick={() => reprocess.mutate()}>
                  <RefreshCw /> {reprocess.isPending ? "Starting…" : "Reprocess the last days"}
                </Button>
              </div>
            )}
            <FormError error={reprocess.error} />
          </AlertDescription>
        </Alert>
      )}
    </Section>
  )
}

type RowProps = {
  address: string
  iface: InterfaceView
  role: InterfaceRole
  onRole: (role: InterfaceRole) => void
  onSaved: (next: InterfacesResponse) => void
}

function InterfaceRow(props: RowProps) {
  const { iface } = props
  return (
    <TableRow>
      <TableCell className="tabular-nums text-muted-foreground">{iface.index}</TableCell>
      <TableCell>
        <InterfaceNameField {...props} />
      </TableCell>
      <TableCell>
        <RoleSelect {...props} />
      </TableCell>
      <TableCell className="text-right tabular-nums">{formatNumber(iface.flowsIn)}</TableCell>
      <TableCell className="text-right tabular-nums">{formatNumber(iface.flowsOut)}</TableCell>
    </TableRow>
  )
}

/** An Interface on a phone: its number and Flows on line one, its name and role as fields under them. */
function interfaceListRow(props: RowProps): ListRow {
  const { iface } = props
  return {
    title: `Interface ${iface.index}`,
    value: (
      <>
        <span>{formatNumber(iface.flowsIn)} in</span>
        <span>{formatNumber(iface.flowsOut)} out</span>
      </>
    ),
    detail: "Flows",
    controls: (
      <div className="flex flex-col gap-2">
        <InterfaceNameField {...props} />
        <RoleSelect {...props} />
      </div>
    ),
  }
}

/** An Interface's name, saved when the field loses focus or on Enter. */
function InterfaceNameField({ address, iface, onSaved }: RowProps) {
  const [name, setName] = useState(iface.name)
  const rename = useSaveMutation({
    mutationFn: () => setInterfaceName(address, iface.index, name),
    onSuccess: onSaved,
  }, {
    success: `Interface ${iface.index} named ${name.trim()}.`,
    failed: `Couldn't name interface ${iface.index}`,
    show: `interface-name-${iface.index}`,
  })
  const commit = () => {
    // On failure the field goes back to the saved name.
    if (name.trim() && name !== iface.name) rename.mutate(undefined, { onError: () => setName(iface.name) })
  }
  // A row can unmount with a name typed but not committed, such as when a turned phone swaps
  // list rows for the table; React sends no blur then, so the last commit runs on the way out.
  const commitLater = useRef(commit)
  useEffect(() => {
    commitLater.current = commit
  })
  useEffect(() => () => commitLater.current(), [])

  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <Input
          id={`interface-name-${iface.index}`}
          className="h-8 w-full max-w-56 min-w-32 font-mono text-ident"
          placeholder="Name this interface"
          value={name}
          maxLength={64}
          aria-label={`Name of interface ${iface.index}`}
          onChange={(e) => setName(e.target.value)}
          onBlur={commit}
          onKeyDown={(e) => e.key === "Enter" && commit()}
        />
        {iface.suggestedWan && <Badge variant="outline">Suggested WAN</Badge>}
        {iface.role === "wan" && !iface.name && (
          <span className="text-xs text-muted-foreground">Name it, or add SNMP, so it survives a reconnect</span>
        )}
        {iface.source && iface.source !== "user" && (
          <span className="text-xs text-muted-foreground">from {iface.source}</span>
        )}
      </div>
      <FormError error={rename.error} />
    </>
  )
}

function RoleSelect({ iface, role, onRole }: RowProps) {
  return (
    <Select value={role || NO_ROLE} onValueChange={(v) => onRole(v === NO_ROLE ? "" : (v as InterfaceRole))}>
      <SelectTrigger size="sm" className="w-full" aria-label={`Role of interface ${iface.index}`}>
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {roleHelp.map((r) => (
          <SelectItem key={r.role || NO_ROLE} value={r.role || NO_ROLE}>
            {r.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

/** What each Interface Role means, under the table where roles are picked. */
function RoleKey() {
  return (
    <div className="flex flex-col gap-2 text-xs text-muted-foreground">
      <dl className="grid gap-x-3 gap-y-1 sm:grid-cols-[auto_1fr]">
        {roleHelp.map((r) => (
          <Fragment key={r.label}>
            <dt className="font-medium text-foreground">{r.label}</dt>
            <dd>{r.meaning}</dd>
          </Fragment>
        ))}
      </dl>
      <p>{snmpAndRoles}</p>
    </div>
  )
}

/** What the picked roles would sort so far: Flows entering the WAN Interfaces are inbound, Flows leaving them outbound. */
function WanTraffic({ interfaces, roles }: { interfaces: InterfaceView[]; roles: Record<number, InterfaceRole> }) {
  const wan = interfaces.filter((i) => roles[i.index] === "wan")
  const sum = (pick: (i: InterfaceView) => number) => wan.reduce((total, i) => total + pick(i), 0)
  return (
    <section aria-label="What these roles sort" className="flex flex-col gap-2 rounded-lg border bg-muted/30 p-4">
      <h3 className="text-sm font-medium">With these roles</h3>
      {wan.length === 0 ? (
        <p className="text-sm text-muted-foreground">Pick a WAN Interface to see inbound and outbound traffic.</p>
      ) : (
        <StatGrid>
          <Stat label="Inbound" value={formatBytes(sum((i) => i.bytesIn))} detail={`${formatNumber(sum((i) => i.flowsIn))} Flows`} />
          <Stat label="Outbound" value={formatBytes(sum((i) => i.bytesOut))} detail={`${formatNumber(sum((i) => i.flowsOut))} Flows`} />
        </StatGrid>
      )}
    </section>
  )
}
