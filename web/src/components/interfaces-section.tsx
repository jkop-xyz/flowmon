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
import { RefreshError } from "@/components/refresh-error"
import { Stat, StatGrid } from "@/components/stat"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ResponsiveTable } from "@/components/responsive-table"
import {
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
import { changed, choose, leftAfter, shown, typeText, without, type Edits } from "@/lib/edits"
import { namesOf, renumbered, rolesOf, suggestion, type Roles } from "@/lib/interface-edits"
import { useSaveMutation } from "@/lib/query-client"
import { interfacesQuery } from "@/lib/queries"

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
  const query = useQuery(interfacesQuery(address, { setup }))
  if (query.isPending) {
    return (
      <Section>
        <SectionHeading title="Interfaces" />
        <SectionSkeleton />
      </Section>
    )
  }
  if (query.isLoadingError) {
    return (
      <Section>
        <SectionHeading title="Interfaces" />
        <QueryError title="Couldn't load Interfaces" error={query.error} />
      </Section>
    )
  }
  return (
    <>
      <RefreshError what="the Interfaces" query={query} />
      <InterfacesEditor
        key={address}
        address={address}
        data={query.data}
        now={query.dataUpdatedAt}
        setup={setup}
        lastPacket={lastPacket}
        onSkip={onSkip}
      />
    </>
  )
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

/**
 * One save of an Exporter's Interfaces at a time: each answer has the whole list, so one built
 * before another save must not arrive after it. The last name typed is also the one that stays.
 */
const saveScope = (address: string) => ({ id: `interfaces-${address}` })

/**
 * The names typed for Interfaces, by number, kept until they are saved: when the field loses
 * focus, on Enter, or on the way out of the page. A field with nothing typed shows the server's
 * name and never saves one. A name whose save failed stays, to try again.
 */
function useTypedNames(address: string, interfaces: InterfaceView[], onSaved: (next: InterfacesResponse) => void) {
  const [typed, setTyped] = useState<Edits<string>>({})
  // By Interface: another one's save says nothing about a name that failed.
  const [errors, setErrors] = useState<Record<string, Error | null>>({})
  const setError = (index: string | number, error: Error | null) => setErrors((now) => ({ ...now, [index]: error }))
  // Names on their way to the server, so Enter, then leaving the field, saves once.
  const sending = useRef<Record<number, string>>({})
  const saved = namesOf(interfaces)
  const unsaved = changed(typed, saved)
  const rename = useSaveMutation({
    mutationFn: (v: { index: number; name: string }) => setInterfaceName(address, v.index, v.name),
    onSuccess: (next, { index, name }) => {
      onSaved(next)
      setError(index, null)
      setTyped((now) => leftAfter(now, { [index]: { value: name, from: name } }, namesOf(next.interfaces)))
    },
    onError: (error, { index }) => setError(index, error),
    onSettled: (_next, _error, { index, name }) => {
      if (sending.current[index] === name) delete sending.current[index]
    },
    scope: saveScope(address),
  }, {
    success: ({ index, name }) => `Interface ${index} named ${name.trim()}.`,
    failed: ({ index }) => `Couldn't name interface ${index}`,
    show: ({ index }) => `interface-name-${index}`,
  })
  const forget = (indexes: Iterable<string | number>) => {
    setTyped((now) => without(now, indexes))
    for (const index of indexes) setError(index, null)
  }
  const commit = ({ index }: InterfaceView) => {
    // While a save is under way, going back to the name it replaces is a change too.
    const name = (index in sending.current ? typed : unsaved)[index]?.value
    if (name === undefined || sending.current[index] === name) return
    if (!name.trim()) return forget([index])
    sending.current[index] = name
    setError(index, null)
    rename.mutate({ index, name })
  }
  // Leaving the page brings no blur, so what is still typed is saved here, for the Interfaces
  // that are still listed.
  const commitAll = useRef(() => {})
  useEffect(() => {
    commitAll.current = () => interfaces.forEach(commit)
  })
  useEffect(() => () => commitAll.current(), [])
  const names = shown(typed, saved)
  return {
    shown: (i: InterfaceView) => names[i.index],
    type: (i: InterfaceView, name: string) => setTyped((now) => typeText(now, saved, String(i.index), name)),
    commit,
    forget,
    errorOf: (index: number) => (index in unsaved ? (errors[index] ?? null) : null),
  }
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
  // Only what the person changed and hasn't saved is kept here. The rest is the server's, so what a
  // poll brings shows at once and is never saved over.
  const [pickedMode, setPickedMode] = useState<ClassificationMode>()
  // undefined while no role was picked: setup then still shows its suggestion. The first pick takes
  // the suggestion along, so it neither goes away nor moves to another Interface from then on.
  const [picks, setPicks] = useState<Edits<InterfaceRole>>()
  const mode = pickedMode ?? data.classificationMode
  const savedRoles = rolesOf(data.interfaces)
  const picked = picks ?? suggestion(data, setup)
  const roles = shown(picked, savedRoles)
  const setLeftPicks = (left: (now: Edits<InterfaceRole>) => Edits<InterfaceRole>) =>
    setPicks((now) => {
      const next = left(now ?? {})
      return Object.keys(next).length > 0 ? next : undefined
    })
  const refresh = (next: InterfacesResponse) => {
    const { queryKey } = interfacesQuery(address)
    queryClient.setQueryData(queryKey, next)
    // Also stops a poll that left before the save, which would put the old state back.
    void queryClient.invalidateQueries({ queryKey })
  }
  const names = useTypedNames(address, data.interfaces, refresh)
  // An edit belongs to an Interface, not to its number: when the Exporter numbers them anew, the
  // edits of the numbers that changed hands go. The last name of one not listed now is kept.
  const [known, setKnown] = useState({ interfaces: data.interfaces, names: namesOf(data.interfaces) })
  if (known.interfaces !== data.interfaces) {
    const moved = renumbered(known.names, data.interfaces)
    const still = Object.entries(known.names).filter(([index]) => !moved.has(index))
    setKnown({ interfaces: data.interfaces, names: { ...Object.fromEntries(still), ...namesOf(data.interfaces) } })
    if (moved.size > 0) {
      names.forget(moved)
      setLeftPicks((now) => without(now, moved))
    }
  }
  const save = useSaveMutation({
    mutationFn: (v: { mode: ClassificationMode; roles: Roles; picks: Edits<InterfaceRole> }) =>
      setClassification(address, v.mode, v.roles),
    onSuccess: (next, sent) => {
      refresh(next)
      setPickedMode((now) => (now === sent.mode ? undefined : now))
      setLeftPicks((now) => leftAfter(now, sent.picks, rolesOf(next.interfaces)))
    },
    scope: saveScope(address),
  }, { success: setup ? "WAN saved." : "Interface classification saved.", failed: "Couldn't save the classification" })
  const reprocess = useSaveMutation({
    mutationFn: () => startReprocess(address),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: interfacesQuery(address).queryKey }),
  }, { success: "Reprocessing started.", failed: "Couldn't start reprocessing" })

  const rowProps = (i: InterfaceView): RowProps => ({
    iface: i,
    role: roles[i.index],
    onRole: (role) => setPicks(choose(picked, savedRoles, String(i.index), role)),
    name: names.shown(i),
    onName: (name) => names.type(i, name),
    onNameDone: () => names.commit(i),
    nameError: names.errorOf(i.index),
  })

  const dirty = mode !== data.classificationMode || data.interfaces.some((i) => roles[i.index] !== i.role)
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
          columns={[
            {
              id: "index",
              header: "#",
              th: { className: "w-12" },
              className: "tabular-nums text-muted-foreground",
              cell: (i) => i.index,
              phone: { slot: "title", cell: (i) => `Interface ${i.index}` },
            },
            { id: "name", header: "Name", cell: (i) => <InterfaceNameField {...rowProps(i)} />, phone: "hidden" },
            { id: "role", header: "Interface Role", th: { className: "w-36" }, cell: (i) => <RoleSelect {...rowProps(i)} />, phone: "hidden" },
            { id: "flows", header: "Flows", desktop: false, cell: () => "Flows", phone: "detail" },
            {
              id: "in",
              header: "Flows in",
              numeric: true,
              cell: (i) => formatNumber(i.flowsIn),
              phone: { slot: "value", cell: (i) => <span>{formatNumber(i.flowsIn)} in</span> },
            },
            {
              id: "out",
              header: "Flows out",
              numeric: true,
              cell: (i) => formatNumber(i.flowsOut),
              phone: { slot: "value", cell: (i) => <span>{formatNumber(i.flowsOut)} out</span> },
            },
          ]}
          // A phone shows an Interface's name and role as fields under its number and Flows.
          open={(i) => ({
            controls: (
              <div className="flex flex-col gap-2">
                <InterfaceNameField {...rowProps(i)} />
                <RoleSelect {...rowProps(i)} />
              </div>
            ),
          })}
        />
      )}
      {data.hasInterfaceNumbers && <RoleKey />}
      {setup && <WanTraffic interfaces={data.interfaces} roles={roles} />}

      {!setup && (
        <Field label="Classification" hint="Applies to Flows from now on.">
          <ClassificationModeField
            idPrefix={`interfaces-${address}`}
            value={mode}
            onChange={(m) => setPickedMode(m === data.classificationMode && !save.isPending ? undefined : m)}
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
        <Button
          size="sm"
          disabled={!dirty || (setup && !hasWAN) || save.isPending}
          onClick={() => save.mutate({ mode, roles, picks: changed(picked, savedRoles) })}
        >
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
  iface: InterfaceView
  role: InterfaceRole
  onRole: (role: InterfaceRole) => void
  name: string
  onName: (name: string) => void
  /** The field lost focus, or Enter. */
  onNameDone: () => void
  nameError: Error | null
}

function InterfaceNameField({ iface, name, onName, onNameDone, nameError }: RowProps) {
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
          onChange={(e) => onName(e.target.value)}
          onBlur={onNameDone}
          onKeyDown={(e) => e.key === "Enter" && onNameDone()}
        />
        {iface.suggestedWan && <Badge variant="outline">Suggested WAN</Badge>}
        {iface.role === "wan" && !iface.name && (
          <span className="text-xs text-muted-foreground">Name it, or add SNMP, so it survives a reconnect</span>
        )}
        {iface.source && iface.source !== "user" && (
          <span className="text-xs text-muted-foreground">from {iface.source}</span>
        )}
      </div>
      <FormError error={nameError} />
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
function WanTraffic({ interfaces, roles }: { interfaces: InterfaceView[]; roles: Roles }) {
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
