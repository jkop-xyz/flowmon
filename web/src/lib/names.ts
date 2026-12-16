import { useQueries, useQuery } from "@tanstack/react-query"

import { fetchHostNames, fetchReverseDNS, type DataSource, type DeviceRef, type HostName, type SourceKind } from "@/lib/api"
import { useDeviceLabels } from "@/lib/devices"
import { useExporters } from "@/lib/exporters"
import { useSources } from "@/lib/sources"

/**
 * The one place the UI looks up what to call an address, an Exporter or a Data Source
 * (#312). Each address is its own query, so a component can ask for its own name; the
 * asks of one render go out as one request.
 */

/** Where an address's name came from, best first. */
export type NameSource = "device" | "label" | "dns" | "answer" | "vendor"

export type AddressName = {
  /** Absent when nothing names it (yet). */
  name?: string
  source?: NameSource
  /** Reverse DNS is still resolving, so a name may come. */
  pending: boolean
  /** The Device that used the address last: its page is where the address leads. */
  device?: DeviceRef
}

/**
 * The best name of an address: the Device's name, the Host Label, reverse DNS, the name it
 * was looked up as (`answer`), and last "<vendor> device". `labels` are the Device names,
 * by MAC, as the Devices page has them.
 */
export function bestName(found: HostName | undefined, labels: Record<string, string>, answer?: string): AddressName {
  const device = found?.device && { ...found.device, label: labels[found.device.mac] ?? found.device.label }
  const pending = !found || found.status === "pending"
  const pick = (name: string | undefined, source: NameSource): AddressName | undefined =>
    name ? { name, source, pending: false, device } : undefined
  const labelled = found?.source === "label"
  return (
    pick(device?.label, "device") ??
    pick(labelled ? found.name : undefined, "label") ??
    pick(labelled ? undefined : found?.name, "dns") ??
    pick(answer, "answer") ??
    (pending ? undefined : pick(device?.vendor && `${device.vendor} device`, "vendor")) ?? { pending, device }
  )
}

/**
 * Gathers the keys asked for within a few milliseconds into one call of `fetchMany`, `max`
 * keys at a time. A key the answer lacks, or a failed call, gives `missing`: a name is
 * never worth an error, the address shows instead.
 */
export function batcher<V>(fetchMany: (keys: string[]) => Promise<Record<string, V>>, missing: V, max = 200) {
  let waiting = new Map<string, ((v: V) => void)[]>()
  let timer: ReturnType<typeof setTimeout> | undefined
  const flush = () => {
    const batch = waiting
    waiting = new Map()
    timer = undefined
    const keys = [...batch.keys()]
    for (let i = 0; i < keys.length; i += max) {
      const chunk = keys.slice(i, i + max)
      fetchMany(chunk).then(
        (found) => chunk.forEach((k) => batch.get(k)!.forEach((resolve) => resolve(found[k] ?? missing))),
        () => chunk.forEach((k) => batch.get(k)!.forEach((resolve) => resolve(missing))),
      )
    }
  }
  return (key: string) =>
    new Promise<V>((resolve) => {
      waiting.set(key, [...(waiting.get(key) ?? []), resolve])
      timer ??= setTimeout(flush, 10)
    })
}

const none: HostName = { status: "none" }
const loadHost = batcher((keys) => fetchHostNames(keys).then((r) => r.names), none)
const loadRemote = batcher((keys) => fetchReverseDNS(keys).then((r) => r.names as Record<string, HostName>), none)

// "host-names" first, so a Host Label change refreshes these too (useLabelInvalidation).
const nameQuery = (kind: "local" | "remote", address: string) => ({
  queryKey: ["host-names", kind, address],
  queryFn: () => (kind === "local" ? loadHost : loadRemote)(address),
  enabled: address !== "",
  staleTime: 60_000,
  refetchInterval: (q: { state: { data?: HostName } }) => (q.state.data?.status === "pending" ? 1500 : false),
})

/**
 * The name of a Local Host: an address, or a Host Label's prefix. `device` is the Device the
 * row stands for, when it knows; `answer` the name the address was looked up as.
 */
export function useLocalName(address: string, { device, answer }: { device?: DeviceRef; answer?: string } = {}): AddressName {
  const labels = useDeviceLabels()
  const data = useQuery(nameQuery("local", address)).data
  return bestName(device ? { ...(data ?? { status: "pending" }), device } : data, labels, answer)
}

/** The name of a Remote IP: reverse DNS, else the name it was looked up as. */
export function useRemoteName(address: string, answer?: string): AddressName {
  return bestName(useQuery(nameQuery("remote", address)).data, {}, answer)
}

/** The names of many Local Hosts, for a table that sorts by name. They share the queries of useLocalName. */
export function useLocalNames(addresses: string[]): Record<string, AddressName> {
  const labels = useDeviceLabels()
  const unique = [...new Set(addresses)].filter(Boolean)
  const found = useQueries({ queries: unique.map((a) => nameQuery("local", a)) })
  return Object.fromEntries(unique.map((a, i) => [a, bestName(found[i].data, labels)]))
}

/** What an Exporter is called: its name, else its address. */
export function useExporterName(address: string): { name?: string; address: string } {
  const exporters = useExporters()
  const name = exporters.data?.exporters.find((e) => e.address === address)?.name
  return { name: name || undefined, address }
}

/** Flowmon's own Log Lines carry this as their Data Source (internal/logstore). */
export const flowmonSource = "flowmon"

export type SourceName = {
  /** "Network devices (Syslog)", "Flowmon", or "unknown source": never the ID. */
  text: string
  /** The source's row on the Sources page, when it still exists. */
  source?: DataSource
  kind?: SourceKind
}

/** What a Data Source is called, from the sources list; an ID it doesn't hold is an "unknown source". */
export function sourceName(id: string, data?: { kinds: SourceKind[]; sources: DataSource[] }): SourceName {
  if (id === flowmonSource) return { text: "Flowmon" }
  const source = data?.sources.find((s) => s.id === id)
  if (!source) return { text: "unknown source" }
  const kind = data?.kinds.find((k) => k.name === source.kind)
  return { text: kind ? `${source.name} (${kind.title})` : source.name, source, kind }
}

/** sourceName with the sources list loaded; `loading` until it is. */
export function useSourceName(id: string): SourceName & { loading: boolean } {
  const sources = useSources()
  return { ...sourceName(id, sources.data), loading: sources.isPending }
}
