import { useEffect, useRef, useState } from "react"
import { Link, useParams, useSearchParams } from "react-router"

import { AuditHistoryLink } from "@/components/audit-log-card"
import { ApproveStep, ExporterActions } from "@/components/exporter-approval"
import { CheckStep, SetupSteps } from "@/components/exporter-setup"
import { flowsSinceApproval, setupStepOf, useSetupInterfaces } from "@/lib/setup"
import { ClassificationHistory } from "@/components/classification-history"
import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { CountingSection } from "@/components/counting-section"
import { InterfacesSection } from "@/components/interfaces-section"
import { EmptyState, Page, QueryError, Section, SectionSkeleton, TimeAgo, WriteGate } from "@/components/page"
import { SamplingSection } from "@/components/sampling-section"
import { SNMPSection } from "@/components/snmp-section"
import { Stat, StatGrid } from "@/components/stat"
import { NamedStatus, Status } from "@/components/status"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { usePageSubject } from "@/hooks/use-page-subject"
import { classificationHistoryId, exportersAnchor } from "@/lib/anchors"
import { ofKind, sortsByInterface, useAttention } from "@/lib/attention"
import { modeHelp } from "@/lib/classification-help"
import { useExporters } from "@/lib/exporters"
import { formatBytes, formatNumber, formatSeconds } from "@/lib/format"
import { isReceiving } from "@/lib/sources"
import { statusWords } from "@/lib/status"
import { AlertTriangle, Cable, ChevronRight, Info } from "lucide-react"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible"
import { ResponsiveTable } from "@/components/responsive-table"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { type DeviationStatus, type ExporterStatus, type Finding, type TemplateStatus, type TimingStatus } from "@/lib/api"

const deviationLabels: Record<string, string> = {
  short_message: "Message shorter than a header",
  wrong_version: "Not IPFIX or NetFlow",
  bad_message_length: "Invalid message length",
  truncated_message: "Message cut off",
  trailing_bytes: "Bytes after the message",
  truncated_set: "Set cut off",
  bad_set_length: "Invalid set length",
  reserved_set_id: "Reserved set ID",
  template_withdrawal_ignored: "Template withdrawal ignored (not allowed over UDP)",
  invalid_template_id: "Invalid Template ID",
  invalid_scope_count: "Invalid scope field count",
  template_too_large: "Template too large",
  empty_template: "Template with zero-length records",
  truncated_template: "Template cut off",
  too_many_templates: "Too many Templates",
  field_length_invalid: "Field length doesn't fit its type",
  unknown_template: "Data dropped: Template never arrived",
  truncated_record: "Record cut off",
  nonzero_padding: "Padding isn't zero",
  sequence_gap: "Sequence number gap",
  exporter_restarted: "Exporter restarted (its uptime started again)",
  too_many_records: "More records claimed than a NetFlow v5 packet holds",
  unknown_version: "Unknown export version",
  decoder_panic: "Decoder error",
}

function deviationLabel(kind: string) {
  return deviationLabels[kind] ?? kind.replaceAll("_", " ")
}

const roleLabels: Record<string, string> = { edge: "Edge", internal: "Internal" }

/** How the Exporter is doing, in one word: waiting, ignored, not seen, silent or healthy. */
export function ApprovalBadge({ exporter, receiving }: { exporter: ExporterStatus; receiving: boolean }) {
  switch (exporter.approval) {
    case "pending":
      return <Status tone="warning" label={`${statusWords.waiting.word} for approval`} />
    case "ignored":
      return <Status tone="idle" label="Ignored" />
  }
  if (!exporter.seen) return <NamedStatus status="waiting" detail="not seen yet" />
  if (!receiving) return <NamedStatus status="silent" />
  // Packets with no Flows in them (Templates only) are not a working export.
  return flowsSinceApproval(exporter) <= 0 ? <NamedStatus status="waiting" detail="no Flows yet" /> : <NamedStatus status="healthy" />
}

/** One Exporter's page. Keyed by address, so what setup decided for one Exporter never carries over to the next. */
export function ExporterPage() {
  const { address = "" } = useParams()
  return <ExporterView key={address} address={address} />
}

/**
 * One Exporter: its setup while it has any left, then its details. The subject is the heading, with
 * what it is, its address and when it was last heard from under it.
 */
function ExporterView({ address }: { address: string }) {
  const query = useExporters()
  const exporter = query.data?.exporters.find((e) => e.address === address)
  usePageSubject(exporter ? exporter.name || exporter.address : address)
  const noWan = ofKind(useAttention(), "exporter-no-wan").some((i) => i.address === address)
  const interfaces = useSetupInterfaces(exporter)
  const step = exporter ? setupStepOf(exporter, interfaces) : undefined
  // Setup is decided once, from the first step this Exporter shows: it runs when that is Approve, or when
  // the page was opened to continue a setup (?setup, after Approve elsewhere), and until Done. An approved
  // Exporter opened later, or a WAN removed in the details, never re-enters it.
  const [search] = useSearchParams()
  const [began, setBegan] = useState<boolean | undefined>(undefined)
  const [finished, setFinished] = useState(false)
  if (step !== undefined && began === undefined) setBegan(step === 0 || search.has("setup"))
  const settingUp = !!began && !finished
  const stepBox = useRef<HTMLDivElement>(null)
  const shownStep = useRef(step)
  // A step that follows another hands focus to its heading, so a keyboard user lands where the page went.
  useEffect(() => {
    if (step === undefined) return
    if (shownStep.current !== undefined && shownStep.current !== step) {
      const heading = stepBox.current?.querySelector<HTMLElement>("h2, h3")
      heading?.setAttribute("tabindex", "-1")
      heading?.classList.add("outline-none")
      heading?.focus()
    }
    shownStep.current = step
  }, [step])
  // Done and Skip leave setup: focus goes to the page heading, where the page now starts.
  const finishSetup = () => {
    setFinished(true)
    setTimeout(() => document.querySelector("h1")?.focus())
  }

  if (query.isPending) {
    return (
      <Page>
        <SectionSkeleton rows={4} />
      </Page>
    )
  }
  if (query.isError) {
    return (
      <Page>
        <QueryError title="Couldn't load the Exporter" error={query.error} />
      </Page>
    )
  }
  if (!exporter) {
    return (
      <Page>
        <EmptyState
          icon={Cable}
          title="No Exporter at this address"
          action={
            <Button asChild size="sm" variant="outline">
              <Link to={`/sources#${exportersAnchor}`}>Back to the Exporters</Link>
            </Button>
          }
        >
          <p>
            Flowmon has not heard from <span className="font-mono">{address}</span>, or it was forgotten. An Exporter
            appears as soon as its first packet arrives.
          </p>
        </EmptyState>
      </Page>
    )
  }

  const now = query.dataUpdatedAt
  const receiving = isReceiving(exporter, now)
  const name = exporter.name || exporter.address
  const approved = exporter.approval === "approved"
  return (
    <Page
      subject={name}
      actions={<ExporterActions exporter={exporter} />}
      facts={
        <>
          <span className="font-mono text-ident">{exporter.address}</span>
          {exporter.seen ? (
            <>
              <span>
                First seen <TimeAgo iso={exporter.firstSeen} now={now} />
              </span>
              <span>
                Last seen <TimeAgo iso={exporter.lastSeen} now={now} />
              </span>
            </>
          ) : (
            <span>Not seen since Flowmon started</span>
          )}
          <ApprovalBadge exporter={exporter} receiving={receiving} />
          {approved && (
            <Badge variant="outline">
              {roleLabels[exporter.role] ?? exporter.role}
              {exporter.role !== "internal" && exporter.classificationMode && <> · {modeHelp[exporter.classificationMode].label}</>}
            </Badge>
          )}
          {noWan && <Status tone="warning" label="No WAN marked" />}
        </>
      }
    >
      <div className="self-start">
        <AuditHistoryLink filter={{ target: exporter.address }} />
      </div>
      {settingUp ? (
        <>
          <SetupSteps
            step={step ?? 1}
            skipsInterfaces={!(sortsByInterface(exporter) && interfaces?.hasInterfaceNumbers)}
          />
          <div ref={stepBox} className="flex flex-col gap-6">
            {step === undefined ? (
              <SectionSkeleton rows={3} />
            ) : step === 2 ? (
              <CheckStep exporter={exporter} interfaces={interfaces} onDone={finishSetup} />
            ) : (
              <WriteGate permission="exporters:write">
                {step === 0 ? (
                  <ApproveStep exporter={exporter} />
                ) : (
                  <InterfacesSection
                    address={address}
                    setup
                    lastPacket={exporter.seen ? exporter.lastSeen : undefined}
                    onSkip={finishSetup}
                  />
                )}
              </WriteGate>
            )}
          </div>
        </>
      ) : (
        <ExporterDetails exporter={exporter} now={now} noWan={noWan} />
      )}
    </Page>
  )
}

/** The page of an approved Exporter: what it sends first, then each setting in a closed row. */
function ExporterDetails({ exporter, now, noWan }: { exporter: ExporterStatus; now: number; noWan: boolean }) {
  const { address } = exporter
  return (
    <>
      <Section title="Traffic" description="Since Flowmon started">
        <StatGrid>
          <Stat label="Datagrams" value={formatNumber(exporter.datagrams)} />
          <Stat label="Messages decoded" value={formatNumber(exporter.messages)} />
          <Stat label="Flows decoded" value={formatNumber(exporter.records)} />
          <Stat label="Export data received" value={formatBytes(exporter.bytes)} />
        </StatGrid>
      </Section>
      <ExporterFindings exporter={exporter} now={now} />
      <Section title="More, once it works">
        <RowList>
          <CollapsibleRow
            title="Classification"
            subtitle="Interface Roles and how Flows are sorted"
            attention={noWan}
            summary={noWan ? <Status tone="warning" label="No WAN marked" /> : undefined}
          >
            <WriteGate permission="exporters:write">
              <InterfacesSection address={address} />
            </WriteGate>
          </CollapsibleRow>
          <CollapsibleRow
            title="Classification history"
            subtitle="Each change is a dashed line on traffic charts"
            holds={(hash) => hash === `#${classificationHistoryId(address)}`}
          >
            <WriteGate permission="exporters:write">
              <ClassificationHistory address={address} />
            </WriteGate>
          </CollapsibleRow>
          <CollapsibleRow title="Counting" subtitle="How its Flows are counted next to other Exporters">
            <WriteGate permission="exporters:write">
              <CountingSection
                key={`${exporter.role}|${(exporter.subnets ?? []).join(",")}|${exporter.multiplePoints}`}
                exporter={exporter}
              />
            </WriteGate>
          </CollapsibleRow>
          <CollapsibleRow title="Sampling" subtitle="Whether its Flows are scaled up">
            <WriteGate permission="exporters:write">
              <SamplingSection key={exporter.samplingRate} exporter={exporter} />
            </WriteGate>
          </CollapsibleRow>
        </RowList>
        <RowList>
          <CollapsibleRow title="SNMP" subtitle="The Data Source that names its interfaces">
            <SNMPSection address={address} />
          </CollapsibleRow>
          <ExporterTemplates exporter={exporter} now={now} />
        </RowList>
      </Section>
    </>
  )
}

/** What the Exporter reports about itself that needs a look: findings, its clock, and what it dropped. */
function ExporterFindings({ exporter, now }: { exporter: ExporterStatus; now: number }) {
  return (
    <>
      {exporter.findings.length > 0 && <Findings findings={exporter.findings} />}
      {exporter.timing && <Timing timing={exporter.timing} />}
      {exporter.deviations.length > 0 && <Deviations deviations={exporter.deviations} now={now} />}
    </>
  )
}

/** Every Template it sent, each a row that opens to its fields. */
function ExporterTemplates({ exporter, now }: { exporter: ExporterStatus; now: number }) {
  return (
    <CollapsibleRow title="Templates" subtitle={`${formatNumber(exporter.templateCount)} received`}>
      {exporter.templates.length === 0 ? (
        <p className="text-sm text-muted-foreground">No Templates received yet.</p>
      ) : (
        <div className="flex flex-col divide-y border-y">
          {exporter.templates.map((t) => (
            <TemplateRow key={`${t.observationDomain}/${t.id}`} template={t} now={now} />
          ))}
        </div>
      )}
      {exporter.templateCount > exporter.templates.length && (
        <p className="text-sm text-muted-foreground">
          Showing {formatNumber(exporter.templates.length)} of {formatNumber(exporter.templateCount)} Templates.
        </p>
      )}
    </CollapsibleRow>
  )
}

function Findings({ findings }: { findings: Finding[] }) {
  return (
    <div className="flex flex-col gap-2">
      {findings.map((f) => (
        <Alert key={f.code} variant={f.severity === "warning" ? "warning" : "default"}>
          {f.severity === "warning" ? <AlertTriangle /> : <Info />}
          <AlertDescription>{f.message}</AlertDescription>
        </Alert>
      ))}
    </div>
  )
}

function Timing({ timing }: { timing: TimingStatus }) {
  const offset = timing.clockOffsetSeconds
  const clock =
    Math.abs(offset) < 2
      ? "In sync"
      : offset > 0
        ? `${formatSeconds(offset)} behind`
        : `${formatSeconds(-offset)} ahead`
  return (
    <Section sub title="Timing">
      <StatGrid>
        <Stat label="Exporter clock vs Flowmon" value={clock} />
        <Stat label="Flow end to export (median)" value={formatSeconds(timing.exportLagSeconds)} />
        <Stat label="Watermark" value={formatSeconds(timing.watermarkSeconds)} />
        <Stat
          label="Flows with estimated times"
          value={`${formatNumber(timing.estimatedTimeFlows)} of ${formatNumber(timing.flows)}`}
        />
      </StatGrid>
      {timing.findings.length > 0 && <Findings findings={timing.findings} />}
    </Section>
  )
}

function Deviations({ deviations, now }: { deviations: DeviationStatus[]; now: number }) {
  return (
    <Section sub title="Deviations and drops">
      <ResponsiveTable
        label="Deviations and drops"
        rows={deviations}
        rowKey={(d) => d.kind}
        listRow={(d) => ({
          title: deviationLabel(d.kind),
          value: formatNumber(d.count),
          detail: (
            <>
              <TimeAgo iso={d.lastSeen} now={now} /> · {d.lastDetail}
            </>
          ),
        })}
        head={
          <TableRow>
            <TableHead>Kind</TableHead>
            <TableHead className="text-right">Count</TableHead>
            <TableHead>Last detail</TableHead>
            <TableHead>Last seen</TableHead>
          </TableRow>
        }
      >
        {deviations.map((d) => (
          <TableRow key={d.kind}>
            <TableCell className="font-medium">{deviationLabel(d.kind)}</TableCell>
            <TableCell className="text-right tabular-nums">{formatNumber(d.count)}</TableCell>
            <TableCell className="max-w-md truncate text-muted-foreground" title={d.lastDetail}>
              {d.lastDetail}
            </TableCell>
            <TableCell className="text-muted-foreground">
              <TimeAgo iso={d.lastSeen} now={now} />
            </TableCell>
          </TableRow>
        ))}
      </ResponsiveTable>
    </Section>
  )
}

function TemplateRow({ template, now }: { template: TemplateStatus; now: number }) {
  const warnings = template.findings.filter((f) => f.severity === "warning").length

  return (
    <Collapsible>
      <CollapsibleTrigger className="group flex w-full flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2 text-left text-sm hover:bg-muted/50">
        <span className="font-medium whitespace-nowrap">
          {template.protocol === "netflow5"
            ? "NetFlow v5 records"
            : `${template.options ? "Options Template" : "Template"} ${template.id}`}
        </span>
        <span className="text-muted-foreground">
          · {{ ipfix: "Observation Domain", netflow9: "Source ID", netflow5: "Engine" }[template.protocol]}{" "}
          {template.protocol === "netflow5"
            ? `${template.observationDomain >> 8}/${template.observationDomain & 255}`
            : template.observationDomain}{" "}
          ·{" "}
          {formatNumber(template.fields.length)} fields
        </span>
        {template.protocol !== "ipfix" && (
          <Badge variant="secondary">{template.protocol === "netflow9" ? "NetFlow v9" : "NetFlow v5"}</Badge>
        )}
        <span className="ml-auto flex items-center gap-2">
          {warnings > 0 && (
            <Badge variant="warning">
              {warnings} warning{warnings === 1 ? "" : "s"}
            </Badge>
          )}
          <span className="text-xs whitespace-nowrap text-muted-foreground">
            Refreshed <TimeAgo iso={template.lastSeen} now={now} />
          </span>
          <ChevronRight aria-hidden className="size-4 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-90" />
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent className="flex flex-col gap-3 px-3 pt-1 pb-3">
        {template.findings.length > 0 && <Findings findings={template.findings} />}
        <ResponsiveTable
          label="Fields"
          rows={template.fields}
          rowKey={(_, i) => String(i)}
          listRow={(f, i) => ({
            title: (
              <>
                <span className="font-normal text-muted-foreground tabular-nums">{i + 1}</span>{" "}
                <span className="font-mono text-ident">{f.name}</span>
                {f.scope && " · Scope"}
              </>
            ),
            value: f.variable ? "variable" : `${f.length} B`,
            detail: `${f.enterprise ? `${f.enterprise}/${f.id}` : f.id} · ${f.type || "unknown"}`,
          })}
          head={
            <TableRow>
              <TableHead className="w-10">#</TableHead>
              <TableHead>Field</TableHead>
              <TableHead>Element</TableHead>
              <TableHead>Type</TableHead>
              <TableHead className="text-right">Length</TableHead>
            </TableRow>
          }
        >
          {template.fields.map((f, i) => (
            <TableRow key={i}>
              <TableCell className="text-muted-foreground tabular-nums">{i + 1}</TableCell>
              <TableCell className="font-mono text-ident">
                {f.name}
                {f.scope && (
                  <Badge variant="outline" className="ml-2">
                    Scope
                  </Badge>
                )}
              </TableCell>
              <TableCell className="text-muted-foreground tabular-nums">
                {f.enterprise ? `${f.enterprise}/${f.id}` : f.id}
              </TableCell>
              <TableCell className="text-muted-foreground">{f.type || "unknown"}</TableCell>
              <TableCell className="text-right tabular-nums">{f.variable ? "variable" : `${f.length} B`}</TableCell>
            </TableRow>
          ))}
        </ResponsiveTable>
      </CollapsibleContent>
    </Collapsible>
  )
}
