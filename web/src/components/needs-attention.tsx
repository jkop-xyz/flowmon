import { Check, CircleDashed, ExternalLink } from "lucide-react"
import type { ReactNode } from "react"

import { Diagnosis } from "@/components/diagnosis"
import { ApproveButton } from "@/components/exporter-approval"
import { Link } from "@/components/link"
import { Section, TimeAgo } from "@/components/page"
import { Status } from "@/components/status"
import { Button } from "@/components/ui/button"
import type { ExporterStatus } from "@/lib/api"
import { attentionItems, useGettingStartedHidden, type AttentionItem, type SetupMode, type SetupStep } from "@/lib/attention"
import { clockTime, formatNumber } from "@/lib/format"
import type { Tone } from "@/lib/status"
import { cn } from "@/lib/utils"

/**
 * The top of the Overview: what needs a person. Getting started until setup is done or dismissed,
 * then one row per problem with its fix, or a single line when nothing is wrong.
 */
export function NeedsAttention({ mode }: { mode: SetupMode }) {
  const { inputs, steps, starting, loading } = mode
  if (loading) return null
  if (starting) return <GettingStarted steps={steps} />
  return <Problems items={attentionItems(inputs)} exporters={inputs.exporters} now={inputs.now} />
}

function GettingStarted({ steps }: { steps: SetupStep[] }) {
  const dismiss = useGettingStartedHidden()
  const next = steps.find((s) => s.state === "todo" && !s.optional)
  return (
    <Section
      title="Getting started"
      description="Flowmon fills in as each step is done."
      action={
        <Button variant="ghost" size="sm" onClick={() => dismiss.mutate(true)} disabled={dismiss.isPending}>
          Hide
        </Button>
      }
    >
      <ol className="flex flex-col divide-y rounded-lg border bg-card">
        {steps.map((step) => (
          <li key={step.id} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3" aria-current={step === next ? "step" : undefined}>
            <StepMark state={step.state} />
            <div className="min-w-48 flex-1">
              <p className={cn("text-sm font-medium", step.state === "later" && "text-muted-foreground")}>
                {step.title}
                {step.optional && <span className="ml-2 font-normal text-muted-foreground">optional</span>}
              </p>
              <p className="text-sm text-muted-foreground">{step.detail}</p>
            </div>
            {step.state === "todo" && <StepAction step={step} primary={step === next} />}
          </li>
        ))}
      </ol>
    </Section>
  )
}

function StepMark({ state }: { state: SetupStep["state"] }) {
  const done = state === "done"
  return (
    <span
      className={cn(
        "flex size-6 shrink-0 items-center justify-center rounded-full border",
        done ? "border-success bg-success/15 text-success" : "text-muted-foreground",
      )}
    >
      {done ? <Check className="size-3.5" aria-label="Done" /> : <CircleDashed className="size-3.5" aria-label={state === "todo" ? "To do" : "Not yet"} />}
    </span>
  )
}

function StepAction({ step, primary }: { step: SetupStep; primary: boolean }) {
  if (step.id === "approve" && step.exporter) {
    return (
      <div className="flex items-center gap-2">
        <Button asChild size="sm" variant="ghost">
          <Link to={step.href ?? "/sources"}>Details</Link>
        </Button>
        <ApproveButton exporter={step.exporter} />
      </div>
    )
  }
  if (!step.href) return null
  return (
    <Button asChild size="sm" variant={primary ? "default" : "outline"}>
      <Link to={step.href}>{actionLabel[step.id]}</Link>
    </Button>
  )
}

const actionLabel: Record<SetupStep["id"], string> = {
  admin: "Open",
  sending: "Guide",
  approve: "Review",
  wan: "Mark it",
  adguard: "Add",
  channel: "Add",
}

/** The button of each row; "unreachable" has none, since nothing else can be opened until Flowmon answers. */
const fixLabel: Record<Exclude<AttentionItem["kind"], "unreachable">, string> = {
  "exporter-waiting": "Review",
  "exporter-no-wan": "Mark it",
  "exporter-silent": "Open",
  "flows-stopped": "Open",
  "source-failing": "Open",
  "channel-failing": "Open",
  "check-failed": "Open",
  "routeros-notice": "Read",
  "routeros-update": "Changelog",
  "events-repeated": "See Activity",
}

/** How a row's problem is drawn: the shared tone and a word for what kind of trouble it is. */
function rowStatus(item: AttentionItem): { tone: Tone; label: string } {
  switch (item.kind) {
    case "exporter-waiting":
      return { tone: "warning", label: "Waiting" }
    case "exporter-no-wan":
      return { tone: "warning", label: "No WAN" }
    case "exporter-silent":
    case "flows-stopped":
      return { tone: "warning", label: "Silent" }
    case "source-failing":
    case "channel-failing":
      return { tone: "failing", label: "Failing" }
    case "check-failed":
    case "unreachable":
      return { tone: "warning", label: "Unknown" }
    case "routeros-notice":
      return { tone: "warning", label: "Security" }
    case "routeros-update":
      return { tone: "idle", label: "Update" }
    case "events-repeated":
      return { tone: "idle", label: "Repeating" }
  }
}

function describe(item: AttentionItem, now: number): ReactNode {
  switch (item.kind) {
    case "exporter-waiting":
      return (
        <>
          <b className="font-medium">{item.subject}</b> is waiting for approval. Flowmon drops its Flows
          {item.droppedRecords > 0 && ` (${formatNumber(item.droppedRecords)} so far)`}.
        </>
      )
    case "exporter-no-wan":
      return (
        <>
          <b className="font-medium">{item.subject}</b> has no WAN Interface marked, so its Flows sort by address.
        </>
      )
    case "exporter-silent":
      return item.seen ? (
        <>
          <b className="font-medium">{item.subject}</b> sent its last Flows <TimeAgo iso={item.lastSeen} now={now} />.
        </>
      ) : (
        <>
          <b className="font-medium">{item.subject}</b> is approved but has sent nothing since Flowmon started.
        </>
      )
    case "flows-stopped":
      return (
        <>
          <b className="font-medium">No Flows are arriving.</b>{" "}
          {item.lastFlow ? (
            <>
              The last came <TimeAgo iso={item.lastFlow} now={now} />
              {item.lastFlowFrom && <> from {item.lastFlowFrom}</>}.
            </>
          ) : (
            "None have arrived since Flowmon started."
          )}
        </>
      )
    case "source-failing":
      return (
        <>
          <b className="font-medium">{item.subject}</b> can't collect
          {item.diagnosis && (
            <>
              <span className="text-muted-foreground">: </span>
              <Diagnosis compact diagnosis={item.diagnosis} className="text-muted-foreground" />
            </>
          )}
        </>
      )
    case "channel-failing":
      return (
        <>
          Channel <b className="font-medium">{item.subject}</b> can't deliver
          {item.diagnosis && (
            <>
              <span className="text-muted-foreground">: </span>
              <Diagnosis compact diagnosis={item.diagnosis} className="text-muted-foreground" />
            </>
          )}
        </>
      )
    case "unreachable":
      return (
        <>
          <b className="font-medium">Can't reach Flowmon</b>
          <span className="text-muted-foreground">, figures from {clockTime(item.lastOkAt)}. Flowmon can't say all is well until it answers.</span>
        </>
      )
    case "check-failed":
      return (
        <>
          <b className="font-medium">Couldn't check {item.subject}</b>
          <span className="text-muted-foreground">: {item.error}. Flowmon can't say all is well until it can.</span>
        </>
      )
    case "routeros-notice":
      return (
        <>
          {item.notices.length === 1 ? (
            <>
              <b className="font-medium">A MikroTik security notice</b>, “{item.notices[0].title}”, came
            </>
          ) : (
            <>
              <b className="font-medium">{item.notices.length} MikroTik security notices</b> came
            </>
          )}{" "}
          out after RouterOS {item.version}, installed on <b className="font-medium">{item.subject}</b>.
          <span className="text-muted-foreground">
            {item.notices.length === 1 ? " Read it to see whether it affects you." : " Read them to see whether they affect you."}
          </span>
        </>
      )
    case "routeros-update":
      return (
        <>
          <b className="font-medium">RouterOS {item.latest}</b> is out on {item.channel}, newer than the {item.version} on{" "}
          <b className="font-medium">{item.subject}</b>.
        </>
      )
    case "events-repeated":
      return item.subject
  }
}

/** A fix that is on MikroTik's site, not in Flowmon. */
const isExternal = (href: string) => href.startsWith("https://")

function Problems({ items, exporters, now }: { items: AttentionItem[]; exporters: ExporterStatus[]; now: number }) {
  if (items.length === 0) {
    return <Status tone="ok" label="Everything is collecting normally." />
  }
  return (
    <Section title="Needs attention" description={`${items.length} ${items.length === 1 ? "thing" : "things"} to look at.`}>
      <ul className="flex flex-col divide-y rounded-lg border bg-card">
        {items.map((item) => {
          const waiting = item.kind === "exporter-waiting" ? exporters.find((e) => e.address === item.address) : undefined
          const { tone, label } = rowStatus(item)
          return (
            // On a phone the status and the buttons share line one, and the words take the full width under them.
            <li key={`${item.kind}:${item.href}:${item.subject}`} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3">
              <Status tone={tone} label={label} className="shrink-0 sm:w-24" />
              <p className="min-w-48 flex-1 text-sm break-words max-sm:order-last max-sm:basis-full">{describe(item, now)}</p>
              <div className="flex items-center gap-2 max-sm:ml-auto">
                {item.kind !== "unreachable" && (
                  <Button asChild size="sm" variant="outline">
                    {isExternal(item.href) ? (
                      <a href={item.href} target="_blank" rel="noreferrer">
                        {fixLabel[item.kind]}
                        <ExternalLink aria-hidden />
                      </a>
                    ) : (
                      <Link to={item.href}>{fixLabel[item.kind]}</Link>
                    )}
                  </Button>
                )}
                {waiting && <ApproveButton exporter={waiting} />}
              </div>
            </li>
          )
        })}
      </ul>
    </Section>
  )
}
