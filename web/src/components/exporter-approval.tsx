import { useQueryClient } from "@tanstack/react-query"
import { MoreHorizontal, ShieldQuestion } from "lucide-react"
import { useState } from "react"

import { ClassificationModeField } from "@/components/classification-mode-field"
import { CountingFields } from "@/components/counting-fields"
import { Field, FormActions, FormError, Section, SectionHeading } from "@/components/page"
import { Button } from "@/components/ui/button"
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu"
import { Input } from "@/components/ui/input"
import { useNavigate } from "@/hooks/use-navigate"
import {
  approveExporter,
  forgetExporter,
  ignoreExporter,
  receiveExporter,
  type ClassificationMode,
  type Counting,
  type ExporterStatus,
} from "@/lib/api"
import { useConfirm } from "@/hooks/use-confirm"
import { useCan } from "@/hooks/use-can"
import { formatNumber } from "@/lib/format"
import { parseSubnets } from "@/lib/subnets"
import { useSaveMutation } from "@/lib/query-client"
import { approveWarning, sendsInterfaces } from "@/lib/setup"
import { exporterPath } from "@/lib/anchors"
import { roots } from "@/lib/queries"

/**
 * Refetches the Exporters. Mutations return its promise from onSuccess, so they stay
 * pending (buttons disabled) until the page shows the decision: otherwise the panel
 * stays up with a live button in between, and a second click approves twice.
 */
function useInvalidate() {
  const queryClient = useQueryClient()
  return () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: roots.exporters }),
      queryClient.invalidateQueries({ queryKey: roots.exporterOptions }),
    ])
}

/** The decisions that drop Flows or throw settings away. Ignore and Forget ask first, naming the cost and the way back. */
function useDecisions(exporter: ExporterStatus) {
  const invalidate = useInvalidate()
  const confirm = useConfirm()
  const name = exporter.name || exporter.address
  const ignore = useSaveMutation({
    mutationFn: () => ignoreExporter(exporter.address),
    onSuccess: invalidate,
  }, {
    success: `${name} ignored.`,
    // Receive approves; a pending Exporter goes back to pending only by being forgotten.
    undo: async () => {
      await (exporter.approval === "pending" ? forgetExporter : receiveExporter)(exporter.address)
      await invalidate()
    },
    failed: `Couldn't ignore ${name}`,
  })
  const forget = useSaveMutation({
    mutationFn: () => forgetExporter(exporter.address),
    onSuccess: invalidate,
  }, { success: `${name} forgotten.`, failed: `Couldn't forget ${name}` })
  const receive = useSaveMutation({
    mutationFn: () => receiveExporter(exporter.address),
    onSuccess: invalidate,
  }, { success: `${name} is received again.`, failed: `Couldn't receive ${name} again` })
  return {
    ignore,
    forget,
    receive,
    askIgnore: async () => {
      const ok = await confirm({
        title: `Ignore ${name}?`,
        body:
          exporter.approval === "pending" ? (
            <p>
              Flowmon drops everything {name} sends without decoding it. The settings you filled in above aren't saved.
              Approve or Forget it later to take it back.
            </p>
          ) : (
            <p>
              {name}'s Flows will be dropped until you receive them again. Its name and settings are kept, so{" "}
              <b>Receive again</b> in its menu brings it back as it was.
            </p>
          ),
        confirmLabel: `Ignore ${name}`,
        destructive: true,
      })
      if (ok) ignore.mutate()
    },
    askForget: async () => {
      const ok = await confirm({
        title: `Forget ${name}?`,
        body: (
          <p>
            Flowmon throws away {name}'s name, role and classification settings. It waits for approval again, and its
            Flows are dropped until you approve it. Flows already stored stay.
          </p>
        ),
        confirmLabel: `Forget ${name}`,
        destructive: true,
      })
      if (ok) forget.mutate()
    },
  }
}

/** What a quick approve chooses, in the form's own words: "as an Edge router, sorted by Interface". */
const approveChoice = (exporter: ExporterStatus) =>
  `as an Edge router, sorted by ${sendsInterfaces(exporter) ? "Interface" : "address"}`

/**
 * Approves a waiting Exporter with the form's own defaults: an Edge router, classified by
 * Interface when its Templates carry them. It asks first, naming the address and the choice,
 * because approving lets that address send data. Everything is changeable on its row afterwards.
 */
export function ApproveButton({ exporter }: { exporter: ExporterStatus }) {
  const invalidate = useInvalidate()
  const confirm = useConfirm()
  const navigate = useNavigate()
  const allowed = useCan("exporters:write")
  const name = exporter.name || exporter.address
  const choice = approveChoice(exporter)
  const approve = useSaveMutation({
    mutationFn: () =>
      approveExporter(exporter.address, {
        name: exporter.name,
        classificationMode: sendsInterfaces(exporter) ? "interface" : "address",
        role: "edge",
        subnets: [],
        multiplePoints: false,
      }),
    // The rest of the setup (the WAN Interface, then the numbers) continues on the Exporter's page.
    onSuccess: () => {
      invalidate()
      void navigate(`${exporterPath(exporter.address)}?setup`)
    },
  }, { success: `${name} approved ${choice}. Change it on its page.`, failed: "Couldn't approve the Exporter" })
  if (!allowed) return null
  const ask = async () => {
    const ok = await confirm({
      title: `Approve ${exporter.address}?`,
      body: (
        <>
          <p>{approveWarning}</p>
          <p>
            Flowmon will take {name} {choice}; change it on its page.
          </p>
        </>
      ),
      confirmLabel: "Approve",
    })
    if (ok) approve.mutate()
  }
  return (
    <Button size="sm" onClick={() => void ask()} disabled={approve.isPending}>
      {approve.isPending ? "Approving…" : "Approve"}
    </Button>
  )
}

/** The first setup step: the form that approves a Pending (or ignored) Exporter, after a confirm that names the risk. */
export function ApproveStep({ exporter }: { exporter: ExporterStatus }) {
  const invalidate = useInvalidate()
  const [name, setName] = useState(exporter.name)
  const interfaceAvailable = sendsInterfaces(exporter)
  // Until picked by hand, the mode follows the Templates: "By interface" once they carry interfaces.
  const [picked, setMode] = useState<ClassificationMode | null>(null)
  const mode = picked ?? (interfaceAvailable ? "interface" : "address")
  const [counting, setCountingState] = useState<Counting>({ role: "edge", subnets: [], multiplePoints: false })
  const [subnetsText, setSubnetsText] = useState("")
  const approve = useSaveMutation({
    mutationFn: () =>
      approveExporter(exporter.address, {
        name,
        classificationMode: mode,
        ...counting,
        subnets: counting.role === "internal" ? parseSubnets(subnetsText) : [],
      }),
    onSuccess: invalidate,
  }, { success: `${name.trim() || exporter.address} approved.`, failed: "Couldn't approve the Exporter" })
  const { ignore, receive, askIgnore } = useDecisions(exporter)
  const confirm = useConfirm()
  const askApprove = async () => {
    const ok = await confirm({
      title: `Approve ${exporter.address}?`,
      body: <p>{approveWarning}</p>,
      confirmLabel: "Approve",
    })
    if (ok) approve.mutate()
  }
  const pending = exporter.approval === "pending"
  const busy = approve.isPending || ignore.isPending || receive.isPending
  const error = approve.error ?? ignore.error ?? receive.error

  return (
    <Section className="rounded-lg border border-warning/40 bg-warning/5 p-4">
      <SectionHeading
        title={
          <>
            <ShieldQuestion className="size-4 text-warning-foreground" />
            {pending ? "This Exporter is waiting for approval" : "This Exporter is ignored"}
          </>
        }
      />
      <p className="text-sm text-muted-foreground">
        {pending
          ? `Flowmon keeps its Templates but drops its Flows until you approve it (${formatNumber(exporter.pendingDroppedRecords)} dropped so far).`
          : `Its datagrams are dropped without decoding (${formatNumber(exporter.ignoredDatagrams)} so far). Receive again takes it back with the settings it had (an Edge router classified by address, if it was never approved). Approve sets them anew.`}
      </p>
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id={`name-${exporter.address}`} label="Name">
          <Input
            id={`name-${exporter.address}`}
            placeholder="e.g. MikroTik"
            value={name}
            maxLength={64}
            onChange={(e) => setName(e.target.value)}
          />
        </Field>
      </div>
      <CountingFields
        idPrefix={`approve-${exporter.address}`}
        value={counting}
        subnetsText={subnetsText}
        onChange={setCountingState}
        onSubnetsText={setSubnetsText}
      />
      {counting.role === "edge" && (
        <Field label="Classification">
          <ClassificationModeField
            idPrefix={`approve-${exporter.address}`}
            value={mode}
            onChange={setMode}
            interfaceAvailable={interfaceAvailable}
          />
        </Field>
      )}
      <FormError error={error} />
      <FormActions>
        {pending ? (
          <Button size="sm" variant="outline" onClick={() => void askIgnore()} disabled={busy}>
            {ignore.isPending ? "Ignoring…" : "Ignore"}
          </Button>
        ) : (
          <Button size="sm" variant="outline" onClick={() => receive.mutate()} disabled={busy}>
            {receive.isPending ? "Receiving…" : "Receive again"}
          </Button>
        )}
        <Button size="sm" onClick={() => void askApprove()} disabled={busy}>
          {approve.isPending ? "Approving…" : "Approve"}
        </Button>
      </FormActions>
    </Section>
  )
}

/** Menu for an approved or ignored Exporter. */
export function ExporterActions({ exporter }: { exporter: ExporterStatus }) {
  const { ignore, forget, receive, askIgnore, askForget } = useDecisions(exporter)
  const error = ignore.error ?? forget.error ?? receive.error
  const allowed = useCan("exporters:write")
  if (exporter.approval === "pending" || !allowed) return null
  return (
    <div className="ml-auto flex items-center gap-2">
      {error && (
        <p className="text-xs text-destructive">
          {error.message}
        </p>
      )}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="icon-sm" aria-label="Exporter actions">
            <MoreHorizontal />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          {exporter.approval === "approved" && (
            <DropdownMenuItem onSelect={() => void askIgnore()}>Ignore this Exporter</DropdownMenuItem>
          )}
          {exporter.approval === "ignored" && (
            <DropdownMenuItem onSelect={() => receive.mutate()}>Receive again</DropdownMenuItem>
          )}
          <DropdownMenuItem onSelect={() => void askForget()}>Forget (ask for approval again)</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
