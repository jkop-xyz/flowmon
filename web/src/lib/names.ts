import { useQueries, useQuery } from "@tanstack/react-query"
import { useEffect, useSyncExternalStore } from "react"

import { fetchHostNames, fetchReverseDNS, type DataSource, type DeviceRef, type HostName, type SourceKind } from "@/lib/api"
import { useDeviceLabelState } from "@/lib/devices"
import { useExporters } from "@/lib/exporters"
import { flowmonSource } from "@/lib/logs"
import { useSources } from "@/lib/sources"

/**
 * The one place the UI looks up what to call an address, an Exporter or a Data Source.
 * Each address is its own query, so a component can ask for its own name; the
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
 * by MAC, as the Devices page has them. Once they have loaded they decide, so a name that
 * was cleared is gone; `undefined` while they load, when the server's label stands in.
 */
export function bestName(found: HostName | undefined, labels: Record<string, string> | undefined, answer?: string): AddressName {
  const device = found?.device && { ...found.device, label: labels ? labels[found.device.mac] : found.device.label }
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
 * How an address shows: `lead` first, then `second`, quieter. A name that only guesses from the
 * vendor never leads, since a home holds many "Apple device"s: the address does, the guess after
 * it. A real name leads, with the address after it when `withAddress`.
 */
export type ShownName = { lead: string; leadIsAddress: boolean; second?: string }

export function shownName(found: AddressName, address: string, withAddress: boolean): ShownName {
  if (!found.name) return { lead: address, leadIsAddress: true }
  if (found.source === "vendor") return { lead: address, leadIsAddress: true, second: found.name }
  return { lead: found.name, leadIsAddress: false, second: withAddress ? address : undefined }
}

// The names on screen, each with the addresses that show it and how many times.
const onScreen = new Map<string, Map<string, number>>()
const watchers = new Set<() => void>()
const changed = () => watchers.forEach((w) => w())

function show(name: string, address: string) {
  const addresses = onScreen.get(name) ?? new Map<string, number>()
  onScreen.set(name, addresses.set(address, (addresses.get(address) ?? 0) + 1))
  changed()
  return () => {
    const n = addresses.get(address)! - 1
    if (n > 0) addresses.set(address, n)
    else addresses.delete(address)
    if (addresses.size === 0) onScreen.delete(name)
    changed()
  }
}

const watch = (w: () => void) => {
  watchers.add(w)
  return () => void watchers.delete(w)
}

/**
 * Marks `name` as shown for `address` while the component is mounted, and says whether another
 * address on screen shows the same name. Two rows that read the same then each show their
 * address, wherever they are.
 */
export function useSharedName(name: string | undefined, address: string): boolean {
  useEffect(() => (name ? show(name, address) : undefined), [name, address])
  return useSyncExternalStore(watch, () => !!name && (onScreen.get(name)?.size ?? 0) > 1)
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

/** What the server says of a Local Host, for a page that explains where its name came from. */
export function useHostName(address: string): HostName | undefined {
  return useQuery(nameQuery("local", address)).data
}

/**
 * The name of a Local Host: an address, or a Host Label's prefix. `device` is the Device the
 * row stands for, when it knows; `null` says to leave the Device out (a list on that
 * Device's own page). `dnsOnly` leaves out a Host Label's name, which every address in its
 * prefix would repeat. `answer` is the name the address was looked up as.
 */
export function useLocalName(
  address: string,
  { device, dnsOnly, answer }: { device?: DeviceRef | null; dnsOnly?: boolean; answer?: string } = {},
): AddressName {
  const { labels, loaded } = useDeviceLabelState()
  let found = useHostName(address)
  if (device === null && found) found = { ...found, device: undefined }
  if (dnsOnly && found?.source === "label") found = { ...found, name: undefined, source: undefined }
  return bestName(device ? { ...(found ?? { status: "pending" }), device } : found, loaded ? labels : undefined, answer)
}

/** The name of a Remote IP: reverse DNS, else the name it was looked up as. */
export function useRemoteName(address: string, answer?: string): AddressName {
  return bestName(useQuery(nameQuery("remote", address)).data, undefined, answer)
}

/** The names of many Local Hosts, for a table that sorts by name. They share the queries of useLocalName. */
export function useLocalNames(addresses: string[]): Record<string, AddressName> {
  const { labels, loaded } = useDeviceLabelState()
  const unique = [...new Set(addresses)].filter(Boolean)
  const found = useQueries({ queries: unique.map((a) => nameQuery("local", a)) })
  return Object.fromEntries(unique.map((a, i) => [a, bestName(found[i].data, loaded ? labels : undefined)]))
}

/** What an Exporter is called: its name, else its address. */
export function useExporterName(address: string): { name?: string; address: string } {
  const exporters = useExporters()
  const name = exporters.data?.exporters.find((e) => e.address === address)?.name
  return { name: name || undefined, address }
}

export type SourceName = {
  /** "Network devices (Syslog)", "Flowmon", "deleted source", or "unknown source" when the list didn't load: never the ID. */
  text: string
  /** The source's row on the Sources page, when it still exists. */
  source?: DataSource
  kind?: SourceKind
}

/**
 * What a Data Source is called, from the sources list. An ID the list doesn't hold is a
 * "deleted source"; when `among` (the IDs shown together) holds several, each is numbered,
 * "deleted source 2", so they can be told apart without their IDs.
 */
export function sourceName(id: string, data?: { kinds: SourceKind[]; sources: DataSource[] }, among: string[] = [id]): SourceName {
  if (id === flowmonSource) return { text: "Flowmon" }
  if (!data) return { text: "unknown source" } // the list failed to load: it can't say it is gone
  const source = data.sources.find((s) => s.id === id)
  if (!source) {
    const deleted = [...new Set(among)].filter((x) => x !== flowmonSource && !data.sources.some((s) => s.id === x))
    return { text: deleted.length > 1 ? `deleted source ${deleted.indexOf(id) + 1}` : "deleted source" }
  }
  const kind = data.kinds.find((k) => k.name === source.kind)
  return { text: kind ? `${source.name} (${kind.title})` : source.name, source, kind }
}

/** sourceName with the sources list loaded; `loading` until it is, when it says nothing. */
export function useSourceName(id: string, among?: string[]): SourceName & { loading: boolean } {
  const sources = useSources()
  if (sources.isPending) return { text: "", loading: true }
  return { ...sourceName(id, sources.data, among), loading: false }
}
