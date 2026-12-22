import { useQueries, useQuery, useQueryClient } from "@tanstack/react-query"

import {
  fetchGettingStarted,
  fetchInterfaces,
  fetchNotificationEvents,
  fetchSettings,
  fetchStatus,
  saveGettingStarted,
  sharedChannels,
  type Channel,
  type CollectionStatus,
  type DataSource,
  type DeviceSoftware,
  type Diagnosis,
  type ExporterStatus,
  type InterfacesResponse,
  type ListenerStatus,
  type NotificationEvent,
  type RouterOSOverview,
  type SecurityNotice,
} from "@/lib/api"
import { exporterPath } from "@/lib/anchors"
import { diagnosisOf } from "@/lib/diagnosis"
import { useExporters } from "@/lib/exporters"
import { useConnection } from "@/hooks/use-connection"
import { isUnreachable } from "@/lib/connection"
import { byRuleAndKind, groupEvents, repeatedSummary } from "@/lib/event-groups"
import { useSaveMutation } from "@/lib/query-client"
import { useRouterOS } from "@/lib/overview"
import { flowDestination } from "@/lib/receive-address"
import { isReceiving, sourcesLink, useSources } from "@/lib/sources"

/** Something that needs a person: what it is, what to call it, and where to deal with it. */
export type AttentionItem =
  | {
      /** A new router whose Flows Flowmon drops until it is approved. */
      kind: "exporter-waiting"
      subject: string
      href: string
      address: string
      droppedRecords: number
    }
  | {
      /** An approved router classified by interface, with no WAN Interface marked. */
      kind: "exporter-no-wan"
      subject: string
      href: string
      address: string
    }
  | {
      /** An approved router that sent nothing lately, or hasn't since Flowmon started. */
      kind: "exporter-silent"
      subject: string
      href: string
      address: string
      /** False for one that never sent anything since Flowmon started. */
      seen: boolean
      lastSeen: string
    }
  | {
      /** No Flows arrive from any approved router. */
      kind: "flows-stopped"
      subject: string
      href: string
      lastFlow?: string
      lastFlowFrom?: string
    }
  | {
      /** Something Flowmon couldn't look up, so it can't say all is well. */
      kind: "check-failed"
      subject: string
      href: string
      error: string
    }
  | {
      /** The browser can't reach Flowmon, so every figure here is old and Flowmon can't say all is well. */
      kind: "unreachable"
      subject: string
      href: string
      /** When any request last succeeded, in ms. */
      lastOkAt: number
    }
  | {
      /** A Data Source that can't collect. */
      kind: "source-failing"
      subject: string
      href: string
      sourceKind: string
      diagnosis?: Diagnosis
    }
  | {
      /** A Notification Channel that can't deliver: its last test or its latest message failed. */
      kind: "channel-failing"
      subject: string
      href: string
      diagnosis?: Diagnosis
    }
  | {
      /**
       * MikroTik published security notices after the RouterOS these devices run came out, so
       * that release can't hold their fixes. `href` is the notice, or MikroTik's list of them.
       */
      kind: "routeros-notice"
      subject: string
      href: string
      version: string
      /** Newest first. */
      notices: SecurityNotice[]
    }
  | {
      /** A newer RouterOS is out on these devices' update channel. `href` is its changelog. */
      kind: "routeros-update"
      subject: string
      href: string
      version: string
      latest: string
      channel: string
    }
  | {
      /** The same Event over and over, grouped: "Phone bypassed AdGuard Home 42× to 15 addresses". */
      kind: "events-repeated"
      subject: string
      href: string
      count: number
      /** The day holds more Events than were counted, so the count is of the newest. */
      partial: boolean
    }

export type AttentionKind = AttentionItem["kind"]

/** A lookup that failed: what it was for, why, and where to go about it. */
export type Unchecked = { what: string; reason: string; href: string }

export type AttentionInputs = {
  exporters: ExporterStatus[]
  sources: DataSource[]
  /** Each Exporter's Interfaces by address, for those loaded so far; a missing one is unknown, not empty. */
  interfaces: Record<string, InterfacesResponse | undefined>
  /** The Notification Channels, once they are read. */
  channels?: Channel[]
  /** The newest of the last day's Events, newest first. */
  events?: NotificationEvent[]
  /** How many Events the last day holds, which is more than `events` when the newest page is full. */
  eventsTotal?: number
  /** Whether Flows arrive, once the status is read. */
  collection?: CollectionStatus
  /** When the Exporters were read, in ms: what "silent" is measured from. */
  now: number
  /** The lookups that failed. Each is a row, so a failed lookup never reads as "all is well". */
  unchecked?: Unchecked[]
  /** Set while Flowmon can't be reached: when data last arrived, in ms. */
  unreachableSince?: number
  /** What the MikroTik devices run, the newest RouterOS and MikroTik's security notices, once read. */
  routeros?: RouterOSOverview
}

/** How many of the last day's Events one request asks for: the most the API gives. */
export const eventsWindow = 200

/** The part of a query that decides whether Flowmon can speak for what it reads. */
type QueryState = { isPending: boolean; isError: boolean; error: unknown }

/** One lookup an answer depends on: what it is for, and where to go about it. */
export type Check = { what: string; href: string; query: QueryState }

/**
 * Whether every lookup has answered (`ready`), and the ones that failed. Until it is ready Flowmon
 * can't say what needs attention, and a failed lookup is itself something to say.
 */
export function readChecks(checks: Check[]) {
  return {
    ready: checks.every((c) => !c.query.isPending),
    unchecked: checks
      // Flowmon being out of reach is the connection banner's to say, once, not one "Unknown" per lookup.
      .filter((c) => c.query.isError && !isUnreachable(c.query.error))
      .map((c): Unchecked => ({ what: c.what, href: c.href, reason: c.query.error instanceof Error ? c.query.error.message : "no answer" })),
  }
}

/** How many times the same Event repeats before the strip calls it out. */
export const repeatedFrom = 3

/** The Sources page and its sidebar badge count these; the Notifications badge counts the Channels. */
export const sourceKinds: AttentionKind[] = ["exporter-waiting", "exporter-no-wan", "exporter-silent", "flows-stopped", "source-failing"]

export const channelsLink = "/notifications/channels"
export const activityLink = "/activity"

const exporterLink = exporterPath

/** Whether Flows from this Exporter are sorted by Interface Role, so its Interfaces decide what counts as WAN. */
export const sortsByInterface = (e: ExporterStatus) =>
  e.approval === "approved" && e.role === "edge" && e.classificationMode === "interface"

/**
 * An Exporter that sorts Flows by Interface Role has no WAN Interface marked, so they fall back to
 * addresses. Not known (false) until its Interfaces are loaded; `ready` holds the all-clear back
 * until they are.
 */
function lacksWan(e: ExporterStatus, interfaces?: InterfacesResponse) {
  return (
    sortsByInterface(e) &&
    !!interfaces?.hasInterfaceNumbers &&
    !interfaces.interfaces.some((i) => i.role === "wan")
  )
}

/** A Channel's latest message that was sent or failed, as `events` (newest first) show it. */
export type ChannelDelivery = { failed: boolean; at: number; error?: string }

/** Each Channel's latest sent or failed delivery in `events` (newest first). */
export function latestDeliveries(events: NotificationEvent[]) {
  const latest = new Map<string, ChannelDelivery>()
  for (const e of events) {
    for (const d of e.deliveries) {
      if ((d.state === "failed" || d.state === "sent") && !latest.has(d.channel)) {
        latest.set(d.channel, { failed: d.state === "failed", at: new Date(e.time).getTime(), error: d.error })
      }
    }
  }
  return latest
}

/**
 * Whether a Channel can deliver, and what says so: `problem` (it is unusable), its last `test`, or
 * its latest message (`send`), whichever of those two is newer. A test that failed and a message
 * sent since is not failing, and a message that failed after a good test is.
 */
export function channelHealth(c: Channel, delivery?: ChannelDelivery) {
  const testedAt = c.lastTest?.at ?? c.testedAt
  // Someone who can't see why a Channel fails gets `failing`; with no test behind it, it is unusable.
  const testFailed = c.lastTest ? !c.lastTest.ok : !!c.failing
  const unusable = !!c.problem || (!!c.failing && !testedAt)
  const deliveryDecides = !!delivery && (!testedAt || delivery.at > new Date(testedAt).getTime())
  const failed = unusable || (deliveryDecides ? delivery.failed : testFailed)
  const by: "problem" | "send" | "test" | undefined = unusable ? "problem" : deliveryDecides ? "send" : testedAt ? "test" : undefined
  const diagnosis = !failed
    ? undefined
    : c.problem
      ? diagnosisOf({ error: c.problem })
      : deliveryDecides
        ? diagnosisOf({ error: delivery.error || undefined })
        : c.lastTest && diagnosisOf(c.lastTest)
  return { failed, by, delivery: deliveryDecides ? delivery : undefined, diagnosis }
}

/** The enabled Channels that can't deliver, by `channelHealth`. */
function failingChannels(channels: Channel[], events: NotificationEvent[]) {
  const latest = latestDeliveries(events)
  return channels.flatMap((c) => {
    if (!c.enabled) return []
    const h = channelHealth(c, latest.get(c.id))
    return h.failed ? [{ name: c.name, diagnosis: h.diagnosis }] : []
  })
}

/** The Events of the last day, newest first: what decides whether a Channel's latest message failed. */
export const recentEventsQuery = {
  queryKey: ["notification-events", "attention"],
  queryFn: ({ signal }: { signal: AbortSignal }) =>
    fetchNotificationEvents({ from: new Date(Date.now() - 24 * 3600_000).toISOString(), limit: eventsWindow }, signal),
  refetchInterval: 30_000,
}

/** Every problem that needs a person, most urgent first: Flows dropped, Flows misclassified, a source or Channel failing, repeats. */
export function attentionItems({
  exporters,
  sources,
  interfaces,
  channels = [],
  events = [],
  eventsTotal = 0,
  collection,
  now,
  unchecked = [],
  unreachableSince,
  routeros,
}: AttentionInputs): AttentionItem[] {
  const named = (e: ExporterStatus) => e.name || e.address
  return [
    // The lookups that failed for it are dropped (the banner says it once), so this is the one row that keeps all-clear away.
    ...(unreachableSince === undefined
      ? []
      : [{ kind: "unreachable", subject: "Flowmon", href: "/", lastOkAt: unreachableSince } satisfies AttentionItem]),
    ...unchecked.map((u): AttentionItem => ({ kind: "check-failed", subject: u.what, href: u.href, error: u.reason })),
    ...(collection?.quiet
      ? [
          {
            kind: "flows-stopped",
            subject: "Flows",
            href: "/sources",
            lastFlow: collection.lastFlow,
            lastFlowFrom: collection.lastFlowFrom,
          } satisfies AttentionItem,
        ]
      : []),
    ...exporters
      .filter((e) => e.approval === "pending")
      .map(
        (e): AttentionItem => ({
          kind: "exporter-waiting",
          subject: named(e),
          href: exporterLink(e.address),
          address: e.address,
          droppedRecords: e.pendingDroppedRecords,
        }),
      ),
    ...exporters
      .filter((e) => lacksWan(e, interfaces[e.address]))
      .map(
        (e): AttentionItem => ({
          kind: "exporter-no-wan",
          subject: named(e),
          href: exporterLink(e.address),
          address: e.address,
        }),
      ),
    // When every router is silent the line above says so once; one silent router is its own row.
    ...(collection?.quiet
      ? []
      : exporters
          .filter((e) => e.approval === "approved" && (!e.seen || !isReceiving(e, now)))
          .map(
            (e): AttentionItem => ({
              kind: "exporter-silent",
              subject: named(e),
              href: exporterLink(e.address),
              address: e.address,
              seen: e.seen,
              lastSeen: e.lastSeen,
            }),
          )),
    ...sources
      .filter((s) => s.health.state === "failing")
      .map(
        (s): AttentionItem => ({
          kind: "source-failing",
          subject: s.name,
          href: sourcesLink(s.kind, s.id),
          sourceKind: s.kind,
          diagnosis: diagnosisOf(s.health),
        }),
      ),
    ...failingChannels(channels, events).map(
      (c): AttentionItem => ({ kind: "channel-failing", subject: c.name, href: channelsLink, diagnosis: c.diagnosis }),
    ),
    ...routerOSItems(routeros),
    // A problem is listed above as what it is; what repeats here is the notices.
    ...byRuleAndKind(groupEvents(events).filter((g) => !g.problem && g.events.length >= repeatedFrom)).map(
      (line): AttentionItem => ({
        kind: "events-repeated",
        subject: repeatedSummary(line),
        href: activityLink,
        count: line.reduce((n, g) => n + g.events.length, 0),
        partial: eventsTotal > events.length,
      }),
    ),
  ]
}

/** MikroTik's list of security notices, for a row that has several. */
export const mikrotikNotices = "https://mikrotik.com/supportsec"

const names = new Intl.ListFormat("en", { type: "conjunction" })

/**
 * One row per installed RouterOS that security notices came out after, and one per update that
 * is out, each naming the devices it is about. The Overview's RouterOS cards may be off, so a
 * notice is never hidden.
 */
function routerOSItems(routeros: RouterOSOverview | undefined): AttentionItem[] {
  const devices = routeros?.devices ?? []
  const group = (ds: DeviceSoftware[], key: (d: DeviceSoftware) => string) => {
    const groups = new Map<string, DeviceSoftware[]>()
    for (const d of ds) groups.set(key(d), [...(groups.get(key(d)) ?? []), d])
    return [...groups.values()]
  }
  const subject = (ds: DeviceSoftware[]) => names.format(ds.map((d) => d.name))
  const notices = group(
    devices.filter((d) => d.released),
    (d) => d.version,
  ).flatMap((ds): AttentionItem[] => {
    const after = (routeros?.notices ?? []).filter((n) => n.published > ds[0].released!)
    if (after.length === 0) return []
    const href = after.length === 1 ? after[0].link : mikrotikNotices
    return [{ kind: "routeros-notice", subject: subject(ds), href, version: ds[0].version, notices: after }]
  })
  const updates = group(
    devices.filter((d) => d.updateAvailable && d.latest),
    (d) => `${d.version} ${d.latest!.version} ${d.channel}`,
  ).map(
    (ds): AttentionItem => ({
      kind: "routeros-update",
      subject: subject(ds),
      href: ds[0].latest!.changelog,
      version: ds[0].version,
      latest: ds[0].latest!.version,
      channel: ds[0].channel,
    }),
  )
  return [...notices, ...updates]
}

/** The items of one kind, typed as that kind. */
export function ofKind<K extends AttentionKind>(items: AttentionItem[], kind: K) {
  return items.filter((i): i is Extract<AttentionItem, { kind: K }> => i.kind === kind)
}

/** The items of any of these kinds. */
export const ofKinds = (items: AttentionItem[], kinds: AttentionKind[]) => items.filter((i) => kinds.includes(i.kind))

/**
 * What the Needs attention list and Getting started both read: the Sources page's queries, the
 * Channels, the last day's Events and whether Flows arrive. The Interfaces of Exporters that sort by
 * Interface share their cache with the Interfaces section, so opening a row costs no extra request.
 * `ready` is true once every one has answered; `unchecked` lists the ones that failed.
 */
export function useAttentionInputs(): AttentionInputs & { listeners: ListenerStatus[]; ready: boolean } {
  const exportersQuery = useExporters()
  const sourcesQuery = useSources()
  const exporters = exportersQuery.data?.exporters
  const sortedByInterface = (exporters ?? []).filter(sortsByInterface)
  const loaded = useQueries({
    queries: sortedByInterface.map((e) => ({
      queryKey: ["interfaces", e.address],
      queryFn: ({ signal }: { signal: AbortSignal }) => fetchInterfaces(e.address, signal),
      refetchInterval: 30_000,
    })),
  })
  const channels = useQuery({
    queryKey: ["notification-channels"],
    queryFn: ({ signal }) => sharedChannels.list(signal),
    refetchInterval: 60_000,
  })
  const events = useQuery(recentEventsQuery)
  const status = useQuery({ queryKey: ["status"], queryFn: ({ signal }) => fetchStatus(signal), refetchInterval: 15_000 })
  const routeros = useRouterOS()
  const { lastOkAt, unreachable } = useConnection()
  const { ready, unchecked } = readChecks([
    { what: "the Exporters", href: "/sources", query: exportersQuery },
    { what: "the Data Sources", href: "/sources", query: sourcesQuery },
    ...sortedByInterface.map((e, i) => ({ what: `the Interfaces of ${e.name || e.address}`, href: exporterLink(e.address), query: loaded[i] })),
    { what: "the Notification Channels", href: channelsLink, query: channels },
    { what: "the Events of the last day", href: activityLink, query: events },
    { what: "whether Flows arrive", href: "/sources", query: status },
    // It may wait seconds on MikroTik, so the rest doesn't wait for it; a failure still counts.
    { what: "what RouterOS the devices run", href: sourcesLink("snmp"), query: { ...routeros, isPending: false } },
  ])
  return {
    exporters: exporters ?? [],
    sources: sourcesQuery.data?.sources ?? [],
    interfaces: Object.fromEntries(sortedByInterface.map((e, i) => [e.address, loaded[i].data])),
    channels: channels.data,
    events: events.data?.events,
    eventsTotal: events.data?.total,
    collection: status.data?.collection,
    now: exportersQuery.dataUpdatedAt,
    unchecked,
    unreachableSince: unreachable ? lastOkAt : undefined,
    routeros: routeros.data,
    listeners: exportersQuery.data?.listeners ?? [],
    ready,
  }
}

/** What needs attention now. */
export function useAttention() {
  return attentionItems(useAttentionInputs())
}

/** One step of Getting started. `later` is a step that has to wait for the one before it. */
export type SetupStep = {
  id: "admin" | "sending" | "approve" | "wan" | "adguard" | "channel"
  title: string
  state: "done" | "todo" | "later"
  optional: boolean
  /** What to do, or what was found, in a line. */
  detail: string
  href?: string
  /** The waiting Exporter the Approve button acts on. */
  exporter?: ExporterStatus
}

const plural = (n: number, one: string) => `${n} ${n === 1 ? one : `${one}s`}`

/**
 * The first-run checklist, read from live state. Nothing is remembered about a step, so the list
 * is right the next time someone looks. The required steps are a router sending, approved and
 * classified; AdGuard Home and a Channel are optional.
 */
export function setupSteps({
  exporters,
  sources,
  channels,
  listeners,
  publicUrl,
}: Pick<AttentionInputs, "exporters" | "sources" | "channels"> & { listeners: ListenerStatus[]; publicUrl?: string }): SetupStep[] {
  const sending = exporters.filter((e) => e.approval !== "ignored")
  const pending = exporters.filter((e) => e.approval === "pending")
  const approved = exporters.filter((e) => e.approval === "approved")
  const destination = flowDestination(listeners, publicUrl)
  const hasAdguard = sources.some((s) => s.kind === "adguard")
  const hasChannel = (channels ?? []).length > 0
  const name = (e: ExporterStatus) => e.name || e.address
  return [
    { id: "admin", title: "Admin account created", state: "done", optional: false, detail: "You are signed in." },
    {
      id: "sending",
      title: "Router sending Flows",
      state: sending.length > 0 ? "done" : "todo",
      optional: false,
      detail:
        sending.length > 0
          ? `${plural(sending.length, "router")} sending.`
          : destination
            ? `Point the router's IPFIX or NetFlow export at ${destination}.`
            : "Flowmon isn't listening for Flows: no collector address is configured.",
      href: sending.length > 0 ? undefined : "/guide/mikrotik",
    },
    {
      id: "approve",
      title: "Router approved",
      state: approved.length > 0 ? "done" : pending.length > 0 ? "todo" : "later",
      optional: false,
      detail:
        approved.length > 0
          ? `${plural(approved.length, "router")} approved.`
          : pending.length > 0
            ? `${name(pending[0])} is waiting, and Flowmon drops its Flows (${pending[0].pendingDroppedRecords.toLocaleString("en")} so far).`
            : "A router that sends shows up here to approve.",
      href: pending.length > 0 ? exporterLink(pending[0].address) : undefined,
      exporter: pending[0],
    },
    {
      id: "wan",
      title: "WAN Interface marked",
      state: "later",
      optional: false,
      detail: "Once a router is approved, Needs attention says if one of its Interfaces still has to be marked.",
    },
    {
      id: "adguard",
      title: "AdGuard Home added",
      state: hasAdguard ? "done" : "todo",
      optional: true,
      detail: hasAdguard ? "DNS lookups are collected." : "Adds who asked for what, and what was blocked.",
      href: hasAdguard ? undefined : sourcesLink("adguard"),
    },
    {
      id: "channel",
      title: "Channel added",
      state: hasChannel ? "done" : "todo",
      optional: true,
      detail: hasChannel ? "Messages have somewhere to go." : "Where Flowmon sends messages about what needs you.",
      href: hasChannel ? undefined : channelsLink,
    },
  ]
}

/**
 * Getting started is over once a router is approved: from then on what is still open (no WAN
 * Interface marked, say) is a row in Needs attention. An install that is already running never
 * sees the checklist.
 */
export const setupDone = (steps: SetupStep[]) => steps.some((s) => s.id === "approve" && s.state === "done")

export const gettingStartedKey = ["getting-started"]

/**
 * Hides or shows the Getting started list. Hiding says so with an Undo; the Overview's Edit layout
 * brings it back.
 */
export function useGettingStartedHidden() {
  const queryClient = useQueryClient()
  const save = (hidden: boolean) =>
    saveGettingStarted(hidden).then((saved) => {
      queryClient.setQueryData(gettingStartedKey, saved)
      return saved
    })
  return useSaveMutation({
    mutationFn: save,
  }, {
    success: (hidden) => (hidden ? "Getting started hidden. Edit layout brings it back." : "Getting started shown."),
    undo: (hidden) => save(!hidden),
    failed: "Couldn't change Getting started",
  })
}

/** Whether this user hid the Getting started list. */
export function useGettingStarted() {
  return useQuery({
    queryKey: gettingStartedKey,
    queryFn: ({ signal }) => fetchGettingStarted(signal),
    retry: false,
    staleTime: Infinity,
  })
}

/**
 * What the top of the Overview shows: Getting started until a router is approved or the list is
 * hidden, then the problems. `loading` holds it back until every query it reads has answered, so it
 * never flashes the wrong mode and never says all is well on data it doesn't have.
 */
export function useSetupMode() {
  const inputs = useAttentionInputs()
  const dismissal = useGettingStarted()
  const settings = useQuery({ queryKey: ["settings"], queryFn: ({ signal }) => fetchSettings(signal) })
  const steps = setupSteps({ ...inputs, publicUrl: settings.data?.publicUrl.value })
  const loading = !inputs.ready || dismissal.isPending
  return { inputs, steps, loading, starting: !loading && !dismissal.data?.dismissed && !setupDone(steps) }
}

export type SetupMode = ReturnType<typeof useSetupMode>
