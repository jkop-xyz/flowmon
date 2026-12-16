import { Check } from "lucide-react"
import { Link } from "react-router"

import { Section } from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { NamedStatus } from "@/components/status"
import { Button } from "@/components/ui/button"
import { type ExporterStatus, type InterfacesResponse } from "@/lib/api"
import { formatBytes, formatNumber } from "@/lib/format"
import { setupSteps, type SetupStep } from "@/lib/setup"
import { cn } from "@/lib/utils"

/** The three steps as a list, the current one marked. A step the Exporter doesn't need says so. */
export function SetupSteps({ step, skipsInterfaces }: { step: SetupStep; skipsInterfaces: boolean }) {
  return (
    <ol aria-label="Setup" className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
      {setupSteps.map((title, i) => {
        const done = i < step
        const skipped = i === 1 && skipsInterfaces && step === 2
        return (
          <li key={title} aria-current={i === step ? "step" : undefined} className="flex items-center gap-2">
            <span
              aria-hidden
              className={cn(
                "flex size-6 items-center justify-center rounded-full border text-xs tabular-nums",
                done && "border-success bg-success/15 text-success",
                i === step && "border-primary bg-primary text-primary-foreground",
                i > step && "text-muted-foreground",
              )}
            >
              {done ? <Check className="size-3.5" /> : i + 1}
            </span>
            <span className={cn(i === step ? "font-medium" : "text-muted-foreground")}>{title}</span>
            {skipped && <span className="text-xs text-muted-foreground">(not needed)</span>}
          </li>
        )
      })}
    </ol>
  )
}

/** The last step: Flows arrive and are sorted, with what was dropped, and the way on. */
export function CheckStep({
  exporter,
  interfaces,
  onDone,
}: {
  exporter: ExporterStatus
  interfaces: InterfacesResponse | null
  onDone: () => void
}) {
  const wan = interfaces?.interfaces.filter((i) => i.role === "wan") ?? []
  const sum = (pick: (i: (typeof wan)[number]) => number) => wan.reduce((total, i) => total + pick(i), 0)
  const dropped = exporter.deviations.reduce((total, d) => total + d.count, 0) + exporter.pendingDroppedRecords
  const arriving = exporter.records > 0
  return (
    <Section title="Check the numbers" description="Flows should arrive and split into inbound and outbound.">
      {arriving ? (
        <NamedStatus status="healthy" detail="Flows arrive" />
      ) : (
        <NamedStatus status="waiting" detail="no Flows yet; they show up here as soon as the router sends them" />
      )}
      <StatGrid>
        <Stat label="Flows decoded" value={formatNumber(exporter.records)} />
        {wan.length > 0 ? (
          <>
            <Stat label="Inbound" value={formatBytes(sum((i) => i.bytesIn))} detail={`${formatNumber(sum((i) => i.flowsIn))} Flows`} />
            <Stat label="Outbound" value={formatBytes(sum((i) => i.bytesOut))} detail={`${formatNumber(sum((i) => i.flowsOut))} Flows`} />
          </>
        ) : (
          <Stat label="Sorted by" value={exporter.role === "internal" ? "Internal router" : "Address"} />
        )}
        <Stat label="Dropped" value={formatNumber(dropped)} bad={dropped > 0} />
      </StatGrid>
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" onClick={onDone}>
          Done
        </Button>
        <Button asChild size="sm" variant="outline">
          <Link to="/">See it on Overview</Link>
        </Button>
      </div>
    </Section>
  )
}
