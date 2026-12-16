import { useQuery } from "@tanstack/react-query"

import { fetchInterfaces, type ExporterStatus, type InterfacesResponse } from "@/lib/api"
import { sortsByInterface } from "@/lib/attention"

/** Classification by interface needs interface numbers in the Exporter's Templates. */
export const sendsInterfaces = (exporter: ExporterStatus) =>
  exporter.templates.some((t) => !t.options) &&
  exporter.templates.every((t) => t.options || !t.findings.some((f) => f.code === "no_interfaces"))

/** Why approval is a decision: the form and the confirm say it in the same words. */
export const approveWarning = "Only approve addresses you recognise: anyone who can reach the collector port can send data."

/** The three steps, in order. */
export const setupSteps = ["Approve", "Interfaces", "Check the numbers"] as const
export type SetupStep = 0 | 1 | 2

/**
 * The deviations after which Flows are lost: a message, set or record that couldn't be read. The others
 * (a restart, padding, an ignored Template withdrawal, a sequence gap) leave the Flows that did arrive intact.
 */
const droppingDeviations = new Set([
  "short_message",
  "wrong_version",
  "bad_message_length",
  "truncated_message",
  "truncated_set",
  "bad_set_length",
  "unknown_template",
  "truncated_record",
  "too_many_records",
  "unknown_version",
  "decoder_panic",
])

/** How many messages, sets and records the Exporter sent that Flowmon couldn't use. Kernel drops belong to the listener, not to one Exporter. */
export const droppedCount = (exporter: Pick<ExporterStatus, "deviations">) =>
  exporter.deviations.reduce((total, d) => total + (droppingDeviations.has(d.kind) ? d.count : 0), 0)

/** Flows decoded since approval: the Flows dropped while it waited are in its count of Flows decoded too. */
export const flowsSinceApproval = (exporter: Pick<ExporterStatus, "records" | "pendingDroppedRecords">) =>
  exporter.records - exporter.pendingDroppedRecords

/** The Interfaces of an Exporter that sorts by them; null until loaded, and for one that doesn't. */
export function useSetupInterfaces(exporter: ExporterStatus | undefined) {
  const wanted = !!exporter && sortsByInterface(exporter)
  const query = useQuery({
    queryKey: ["interfaces", exporter?.address],
    queryFn: ({ signal }) => fetchInterfaces(exporter!.address, signal),
    enabled: wanted,
  })
  return wanted ? (query.data ?? null) : null
}

/**
 * Where setup stands, from live state alone: Approve until the Exporter is approved, Interfaces while
 * it sorts by Interface and none is WAN (or no Flows have said which Interfaces it has), otherwise the numbers. Undefined while its Interfaces load.
 */
export function setupStepOf(exporter: ExporterStatus, interfaces: InterfacesResponse | null): SetupStep | undefined {
  if (exporter.approval !== "approved") return 0
  if (!sortsByInterface(exporter)) return 2
  if (!interfaces) return undefined
  // A waiting Exporter's Flows were dropped, so its interface numbers show up only once Flows arrive after approval.
  if (!interfaces.hasInterfaceNumbers) return sendsInterfaces(exporter) ? 1 : 2
  return interfaces.interfaces.some((i) => i.role === "wan") ? 2 : 1
}

