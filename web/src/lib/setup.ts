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

