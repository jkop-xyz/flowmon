import { AlertTriangle, ChevronRight } from "lucide-react"
import { useState } from "react"

import { Section, TimeAgo } from "@/components/page"
import { Stat, StatGrid } from "@/components/stat"
import { Status } from "@/components/status"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { ResponsiveTable } from "@/components/responsive-table"
import type { CollectorStatus } from "@/lib/api"
import { formatBytes, formatNumber } from "@/lib/format"
import { rowOpen, type RowChoice } from "@/lib/rows"
import type { RowSummary } from "@/lib/sources"

/**
 * Whether collection is losing data: what each socket received and the kernel dropped,
 * next to what Flowmon itself dropped on the way to the Flow Store.
 */
export function CollectorCard({ status, now }: { status: CollectorStatus; now: number }) {
  const { listeners, pipeline } = status
  const kernelDrops = listeners.reduce((n, l) => n + l.kernelDrops, 0)
  const capped = listeners.filter((l) => l.grantedBuffer > 0 && l.grantedBuffer < l.requestedBuffer)
  const flowmonDrops = pipeline ? pipeline.dropped + pipeline.discarded : 0

  const lost =
    kernelDrops > 0
      ? `The kernel dropped ${formatNumber(kernelDrops)} datagrams`
      : flowmonDrops > 0
        ? `Dropped ${formatNumber(flowmonDrops)} Flows`
        : ""
  const health: RowSummary =
    listeners.length === 0
      ? { text: "Not listening", tone: "warning" }
      : lost
        ? { text: lost, tone: "warning" }
        : { text: "Nothing lost", tone: "ok" }

  // One health line until opened; it opens by itself while something is lost or nothing listens.
  const [choice, setChoice] = useState<RowChoice>(null)
  const open = rowOpen(choice, health.tone === "warning", false)

  return (
    <Collapsible open={open} onOpenChange={setChoice}>
      <Section
        sub
        title="Collector"
        description={
          <>
            {status.lastAccepted ? (
              <>
                Last Flows <TimeAgo iso={status.lastAccepted} now={now} />
                {status.lastAcceptedFrom && <> from {status.lastAcceptedFrom}</>}
              </>
            ) : (
              "No Flows from an approved Exporter since Flowmon started"
            )}
            {" · "}running since <TimeAgo iso={status.started} now={now} />
          </>
        }
        action={
          <>
            <Status tone={health.tone} label={health.text} />
            <CollapsibleTrigger asChild>
              <Button variant="ghost" size="sm" className="group/details">
                Details
                <ChevronRight className="transition-transform group-data-[state=open]/details:rotate-90" />
              </Button>
            </CollapsibleTrigger>
          </>
        }
      >
        <CollapsibleContent className="flex flex-col gap-3">
          {kernelDrops > 0 && (
            <Alert variant="warning">
              <AlertTriangle />
              <AlertTitle>The kernel dropped {formatNumber(kernelDrops)} datagrams</AlertTitle>
              <AlertDescription>
                They arrived faster than Flowmon read them and the socket's receive buffer was full, so their Flows are
                missing. Raise <code className="font-mono">net.core.rmem_max</code> on the host (see the deploy guide), or
                give the container <code className="font-mono">CAP_NET_ADMIN</code> so Flowmon can force a larger buffer.
              </AlertDescription>
            </Alert>
          )}
          {listeners.length === 0 ? (
            <p className="text-sm text-muted-foreground">Not listening: no collector addresses are configured.</p>
          ) : (
            <ResponsiveTable
              label="Listeners"
              rows={listeners}
              rowKey={(l) => l.address}
              columns={[
                { id: "address", header: "Listening on", className: "font-mono text-ident", cell: (l) => l.address, phone: "title" },
                {
                  id: "datagrams",
                  header: "Datagrams",
                  numeric: true,
                  cell: (l) => formatNumber(l.datagrams),
                  phone: { slot: "value", cell: (l) => `${formatNumber(l.datagrams)} datagrams` },
                },
                {
                  id: "drops",
                  header: "Dropped by the kernel",
                  numeric: true,
                  td: (l) => ({ className: l.kernelDrops > 0 ? "text-destructive" : undefined }),
                  cell: (l) => (l.dropsCounted ? formatNumber(l.kernelDrops) : "not reported"),
                  phone: {
                    slot: "detail",
                    cell: (l) => (
                      <span className={l.kernelDrops > 0 ? "text-destructive" : undefined}>
                        {l.dropsCounted ? `${formatNumber(l.kernelDrops)} dropped by the kernel` : "drops not reported"}
                      </span>
                    ),
                  },
                },
                {
                  id: "buffer",
                  header: "Receive buffer",
                  numeric: true,
                  td: (l) => ({ title: `Asked for ${formatBytes(l.requestedBuffer)}` }),
                  cell: (l) => (
                    <>
                      {l.grantedBuffer ? formatBytes(l.grantedBuffer) : "unknown"}
                      {l.grantedBuffer > 0 && l.grantedBuffer < l.requestedBuffer && (
                        <span className="text-muted-foreground"> of {formatBytes(l.requestedBuffer)}</span>
                      )}
                    </>
                  ),
                  phone: {
                    slot: "detail",
                    cell: (l) => (l.grantedBuffer ? `${formatBytes(l.grantedBuffer)} receive buffer` : "receive buffer unknown"),
                  },
                },
              ]}
            />
          )}
          {capped.length > 0 && kernelDrops === 0 && (
            <p className="text-xs text-muted-foreground">
              The kernel granted a smaller receive buffer than Flowmon asked for (it caps it at{" "}
              <code className="font-mono">net.core.rmem_max</code>). That's fine while nothing is dropped; bursts from a busy
              router may need more.
            </p>
          )}
          {pipeline && (
            <StatGrid>
              <Stat label="Flows stored" value={formatNumber(pipeline.written)} />
              <Stat
                label="Dropped: write queue full"
                value={formatNumber(pipeline.dropped)}
                bad={pipeline.dropped > 0}
                title="Flows arrived faster than the Flow Store could write them."
              />
              <Stat
                label="Dropped: too late"
                value={formatNumber(pipeline.late)}
                bad={pipeline.late > 0}
                title="Flows that arrived more than 2 hours past their Watermark. Check the Exporter's clock."
              />
              <Stat
                label="Dropped: dated ahead"
                value={formatNumber(pipeline.future)}
                bad={pipeline.future > 0}
                title="Flows dated more than 14 hours ahead of when they arrived. Check the clocks on the Exporter and on the Flowmon host."
              />
              <Stat
                label="Failed writes"
                value={formatNumber(pipeline.writeErrors)}
                bad={pipeline.writeErrors > 0}
                title="Batches of Flows given up because the Flow Store refused them or failed for 10 minutes. While it doesn't answer, Flows wait. The log says why."
              />
              <Stat
                label="Waiting to be written"
                value={`${formatNumber(pipeline.queued)} of ${formatNumber(pipeline.queueCapacity)}`}
              />
              <Stat
                label="Without addresses"
                value={formatNumber(pipeline.noAddresses)}
                title="Records with no source or destination address, which can't be stored as Flows."
              />
              <Stat label="Options records" value={formatNumber(pipeline.optionsRecords)} title="Metadata, such as interface names." />
              <Stat
                label="NAT events"
                value={formatNumber(pipeline.natEvents)}
                title="NAT sessions being created and deleted. Not traffic, so not Flows; they tell Flowmon the router's WAN address."
              />
              <Stat
                label="Last written"
                value={pipeline.lastWrite ? <TimeAgo iso={pipeline.lastWrite} now={now} /> : "never"}
              />
            </StatGrid>
          )}
          {flowmonDrops === 0 && kernelDrops === 0 && pipeline && pipeline.late === 0 && (
            <p className="text-xs text-muted-foreground">Nothing has been lost since Flowmon started.</p>
          )}
          <p className="text-xs text-muted-foreground">
            The collector starts with Flowmon, so it is set with environment variables:{" "}
            <code className="font-mono text-ident">FLOWMON_FLOW_UDP_ADDRS</code> (the addresses it listens on),{" "}
            <code className="font-mono text-ident">FLOWMON_UDP_RECEIVE_BUFFER_MB</code>, and which Exporters it accepts,{" "}
            <code className="font-mono text-ident">FLOWMON_EXPORTER_AUTO_ACCEPT</code> and{" "}
            <code className="font-mono text-ident">FLOWMON_EXPORTER_ALLOWLIST</code>.
          </p>
        </CollapsibleContent>
      </Section>
    </Collapsible>
  )
}