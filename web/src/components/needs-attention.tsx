import { useQueryClient } from "@tanstack/react-query"
import { Check, CircleCheck, CircleDashed, TriangleAlert } from "lucide-react"
import type { ReactNode } from "react"
import { Link } from "react-router"

import { ApproveButton } from "@/components/exporter-approval"
import { Section } from "@/components/page"
import { Button } from "@/components/ui/button"
import { saveGettingStarted, type ExporterStatus } from "@/lib/api"
import { attentionItems, gettingStartedKey, type AttentionItem, type SetupMode, type SetupStep } from "@/lib/attention"
import { formatNumber } from "@/lib/format"
import { useSaveMutation } from "@/lib/query-client"
import { cn } from "@/lib/utils"

/**
 * The top of the Overview: what needs a person. Getting started until setup is done or dismissed,
 * then one row per problem with its fix, or a single line when nothing is wrong.
 */
export function NeedsAttention({ mode }: { mode: SetupMode }) {
  const { inputs, steps, starting, loading } = mode
  if (loading) return null
  if (starting) return <GettingStarted steps={steps} />
  return <Problems items={attentionItems(inputs)} exporters={inputs.exporters} />
}

function GettingStarted({ steps }: { steps: SetupStep[] }) {
  const queryClient = useQueryClient()
  const dismiss = useSaveMutation({
    mutationFn: () => saveGettingStarted(true),
    onSuccess: (saved) => queryClient.setQueryData(gettingStartedKey, saved),
  }, { success: "Getting started hidden.", failed: "Couldn't hide Getting started" })
  const next = steps.find((s) => s.state === "todo" && !s.optional)
  return (
    <Section
      title="Getting started"
      description="Flowmon fills in as each step is done."
      action={
        <Button variant="ghost" size="sm" onClick={() => dismiss.mutate()} disabled={dismiss.isPending}>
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

const fixLabel: Record<AttentionItem["kind"], string> = {
  "exporter-waiting": "Review",
  "exporter-no-wan": "Mark it",
  "source-failing": "Open",
  "channel-failing": "Open",
  "events-repeated": "See Activity",
}

function describe(item: AttentionItem): ReactNode {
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
    case "source-failing":
      return (
        <>
          <b className="font-medium">{item.subject}</b> can't collect{item.error && <span className="text-muted-foreground">: {item.error}</span>}
        </>
      )
    case "channel-failing":
      return (
        <>
          Channel <b className="font-medium">{item.subject}</b> can't deliver{item.error && <span className="text-muted-foreground">: {item.error}</span>}
        </>
      )
    case "events-repeated":
      return item.subject
  }
}

function Problems({ items, exporters }: { items: AttentionItem[]; exporters: ExporterStatus[] }) {
  if (items.length === 0) {
    return (
      <p className="flex items-center gap-2 text-sm text-muted-foreground">
        <CircleCheck className="size-4 text-success" aria-hidden />
        Everything is collecting normally.
      </p>
    )
  }
  return (
    <Section title="Needs attention" description={`${items.length} ${items.length === 1 ? "thing" : "things"} to look at.`}>
      <ul className="flex flex-col divide-y rounded-lg border bg-card">
        {items.map((item) => {
          const waiting = item.kind === "exporter-waiting" ? exporters.find((e) => e.address === item.address) : undefined
          return (
            <li key={`${item.kind}:${item.href}:${item.subject}`} className="flex flex-wrap items-center gap-x-3 gap-y-2 px-4 py-3">
              <TriangleAlert
                aria-hidden
                className={cn("size-4 shrink-0", item.kind === "events-repeated" ? "text-muted-foreground" : "text-warning-foreground")}
              />
              <p className="min-w-48 flex-1 text-sm break-words">{describe(item)}</p>
              <div className="flex items-center gap-2">
                <Button asChild size="sm" variant="outline">
                  <Link to={item.href}>{fixLabel[item.kind]}</Link>
                </Button>
                {waiting && <ApproveButton exporter={waiting} />}
              </div>
            </li>
          )
        })}
      </ul>
    </Section>
  )
}
