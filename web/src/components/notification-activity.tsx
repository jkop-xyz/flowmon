import { useInfiniteQuery, useQuery } from "@tanstack/react-query"
import { BellRing, CircleAlert, CircleCheck, CircleDashed, CircleSlash, X } from "lucide-react"
import { useSearchParams } from "react-router"

import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { Diagnosis } from "@/components/diagnosis"
import { Link } from "@/components/link"
import { LocalHostName, NameWithAddress } from "@/components/named"
import { Refreshing } from "@/components/refreshing"
import { MuteButton } from "@/components/notification-mute"
import { EmptyState, FormError, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Badge } from "@/components/ui/badge"
import { Status, StatusDots } from "@/components/status"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import {
  type Diagnosis as DiagnosisData,
  type NotificationDelivery,
  type NotificationEvent,
} from "@/lib/api"
import { useDeviceLabels } from "@/lib/devices"
import { groupEvents, groupSummary, type EventGroup } from "@/lib/event-groups"
import { muteEnds, useMutes } from "@/lib/mutes"
import { useSources } from "@/lib/sources"
import type { Tone } from "@/lib/status"
import { useTimeRange } from "@/lib/time-range"
import { activityEventsQuery, deviceQuery, notificationRulesQuery } from "@/lib/queries"

const pageSize = 200
const macPattern = /^([0-9a-f]{2}:){5}[0-9a-f]{2}$/

/** What an Event is about, in plain text for a button's words: a Device's label, or the MAC; "Flows" for collection. */
function subjectName(subject: string, labels: Record<string, string>) {
  if (subject === "collection") return "Flows"
  return labels[subject] ?? subject
}

/**
 * A Device by its best name, as every page names it: from the address it used last, so a name
 * that is only the vendor's guess comes after the address. One with no address yet is its label,
 * else its MAC with the guess after it.
 */
function DeviceName({ mac }: { mac: string }) {
  const device = useQuery(deviceQuery(mac))
  const labels = useDeviceLabels()
  const address = device.data?.addresses[0]?.address
  const ref = { mac, vendor: device.data?.vendor, privateMac: device.data?.privateMac }
  if (address) return <LocalHostName address={address} device={ref} />
  if (labels[mac]) return <span title={mac}>{labels[mac]}</span>
  return <NameWithAddress address={mac} found={ref.vendor ? { name: `${ref.vendor} device`, source: "vendor" } : {}} className="inline" />
}

/**
 * An Event's title or message with its Device named as every page names it. The server writes
 * a Device without a name as "<vendor> <MAC>" ("Google 3c:5a:b4:00:00:34"), which stays the same
 * in a message sent out; here that part reads as DeviceName does ("192.168.88.50 Google device").
 */
function EventText({ text, subject }: { text: string; subject: string }) {
  if (!macPattern.test(subject) || !text.includes(subject)) return text
  return <WithDeviceName text={text} mac={subject} />
}

function WithDeviceName({ text, mac }: { text: string; mac: string }) {
  const device = useQuery(deviceQuery(mac))
  // Until the Device is in, its vendor isn't known, so the text stays as the server wrote it.
  if (device.isPending) return text
  const vendor = device.data?.vendor
  const label = vendor && text.includes(`${vendor} ${mac}`) ? `${vendor} ${mac}` : mac
  const at = text.indexOf(label)
  return (
    <>
      {text.slice(0, at)}
      <DeviceName mac={mac} />
      {text.slice(at + label.length)}
    </>
  )
}

/**
 * The diagnosis of a Data Source failing Event: the one logged with it, or for an Event logged
 * before 2.8.0, the sources list's while that source still fails with the error the Event names.
 * The message then says it in words, with the raw error behind Technical details, instead of
 * ending on the raw error.
 */
function useSourceDiagnosis(e: NotificationEvent): { lead: string; diagnosis: DiagnosisData } | undefined {
  const sources = useSources()
  if (e.rule !== "source_unhealthy" || e.kind !== "unhealthy") return undefined
  const health = sources.data?.sources.find((s) => s.id === e.subject)?.health
  // Only the raw error the Event ends on is compared; the diagnosis is what shows.
  const failing = e.diagnosis ?? (health?.state === "failing" ? health.diagnosis : undefined)
  // A message is on one line, whatever the error was. One logged before 2.8.1 kept its lines.
  const raw = failing && [failing.raw.split(/\s+/).filter(Boolean).join(" "), failing.raw].find((r) => e.body.includes(r))
  if (!failing || raw === undefined) return undefined
  // The built-in message ends ": <error>"; a message of the Rule's own keeps its words.
  const tail = `: ${raw}`
  return { lead: e.body.endsWith(tail) ? `${e.body.slice(0, -tail.length)}.` : e.body, diagnosis: failing }
}

const reasons: Record<string, string> = {
  muted: "muted",
  cooldown: "repeated within the Rule's cooldown",
  learning: "still learning what is normal",
  ongoing: "reported before and still going on",
  network: "its IPv6 network had a message in the last 24 hours",
}

/** Why a delivery failed: its diagnosis's headline, or the error's own text when it has none. */
function DeliveryError({ diagnosis }: { diagnosis: DiagnosisData }) {
  return <Diagnosis diagnosis={diagnosis} compact className="break-words text-destructive" />
}

const deliveryTone: Record<NotificationDelivery["state"], Tone> = { sent: "ok", failed: "failing", pending: "warning", suppressed: "idle" }

/** What became of messages, in a word: any that failed say so first, then any still waiting. */
function deliveryWord(deliveries: NotificationDelivery[]): { tone: Tone; word: string } {
  if (deliveries.length === 0) return { tone: "idle", word: "No Channel" }
  const failed = deliveries.filter((d) => d.state === "failed").length
  if (failed > 0) return { tone: "failing", word: `${failed} failed` }
  if (deliveries.some((d) => d.state === "pending")) return { tone: "warning", word: "Waiting" }
  if (deliveries.every((d) => d.state === "suppressed")) return { tone: "idle", word: "Not sent" }
  return { tone: "ok", word: "Sent" }
}

/** An Event's deliveries on its row: a dot per Channel, and a word for all of them. */
function DeliveryDots({ deliveries }: { deliveries: NotificationDelivery[] }) {
  const { tone, word } = deliveryWord(deliveries)
  return <StatusDots tones={deliveries.map((d) => deliveryTone[d.state])} tone={tone} label={word} />
}

/** One Channel's outcome for an Event, in a line. */
function Delivery({ d, now }: { d: NotificationDelivery; now: number }) {
  let icon = <CircleDashed className="size-4 text-muted-foreground" />
  let text: React.ReactNode
  switch (d.state) {
    case "sent":
      icon = <CircleCheck className="size-4 text-success" />
      text = <>sent {d.sentAt ? <TimeAgo iso={d.sentAt} now={now} /> : null}{d.batch ? " with an earlier message" : ""}</>
      break
    case "failed":
      icon = <CircleAlert className="size-4 text-destructive" />
      text = (
        <>
          failed after {d.attempts} {d.attempts === 1 ? "try" : "tries"}
          {d.diagnosis ? (
            <>
              : <DeliveryError diagnosis={d.diagnosis} />
            </>
          ) : null}
        </>
      )
      break
    case "suppressed":
      icon = <CircleSlash className="size-4 text-muted-foreground" />
      text = <>not sent: {reasons[d.reason ?? ""] ?? d.reason}</>
      break
    default:
      text = (
        <>
          waiting
          {d.next ? <>, next try <TimeUntil iso={d.next} now={now} /></> : null}
          {d.diagnosis ? (
            <>
              ; last try failed: <DeliveryError diagnosis={d.diagnosis} />
            </>
          ) : null}
        </>
      )
  }
  return (
    <li className="flex items-start gap-2 text-sm">
      <span className="mt-0.5 shrink-0">{icon}</span>
      <span className="min-w-0">
        <span className="font-medium">{d.channelName}</span> <span className="text-muted-foreground">{text}</span>
      </span>
    </li>
  )
}

function TimeUntil({ iso, now }: { iso: string; now: number }) {
  const minutes = Math.max(1, Math.round((new Date(iso).getTime() - now) / 60_000))
  return <>in {minutes} {minutes === 1 ? "minute" : "minutes"}</>
}

/**
 * One Event as a row: its title, then its kind and time, and a dot for each Channel its message
 * went to. Open, it shows the message, what failed and why, its links and each delivery.
 */
function EventRow({ e, now, labels, size }: { e: NotificationEvent; now: number; labels: Record<string, string>; size?: "sm" }) {
  const muted = useMutes()[e.subject]
  return (
    <CollapsibleRow
      size={size}
      title={<EventText text={e.title} subject={e.subject} />}
      subtitle={
        <>
          {e.kindLabel} · <TimeAgo iso={e.time} now={now} />
          {muted && <span title={`Muted ${muteEnds(muted)}`}> · Muted</span>}
        </>
      }
      summary={<DeliveryDots deliveries={e.deliveries} />}
    >
      <EventBody e={e} now={now} labels={labels} />
    </CollapsibleRow>
  )
}

function EventBody({ e, now, labels }: { e: NotificationEvent; now: number; labels: Record<string, string> }) {
  const [params, setParams] = useSearchParams()
  const isDevice = macPattern.test(e.subject)
  // A bypass is about a Local Host's address when its MAC isn't known.
  const canMute = isDevice || e.kind === "bypass"
  const diagnosed = useSourceDiagnosis(e)
  // A Device's own link reads as its name, as the row did before Events had links.
  const namedLink = isDevice && e.link?.label === "Device"
  const filterTo = () =>
    setParams((prev) => {
      const next = new URLSearchParams(prev)
      next.set("device", e.subject)
      return next
    })
  return (
    <>
      <p className="whitespace-pre-line break-words text-sm">
        <EventText text={diagnosed ? diagnosed.lead : e.body} subject={e.subject} />
      </p>
      {diagnosed && <Diagnosis diagnosis={diagnosed.diagnosis} />}
      {e.note && <p className="break-words text-sm text-warning-foreground">{e.note}</p>}
      {(e.link || e.moreLinks?.length || canMute) && (
        <p className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-muted-foreground">
          {e.link && (
            <Link to={e.link.path} className="underline underline-offset-4">
              {namedLink ? <DeviceName mac={e.subject} /> : e.link.label}
            </Link>
          )}
          {e.moreLinks?.map((l) => (
            <Link key={l.path} to={l.path} className="underline underline-offset-4">
              {l.label}
            </Link>
          ))}
          {isDevice && !namedLink && <DeviceName mac={e.subject} />}
          {isDevice && params.get("device") !== e.subject && (
            <button type="button" className="underline underline-offset-4 hover:text-foreground" onClick={filterTo}>
              Only this Device
            </button>
          )}
          {canMute && <MuteButton subject={e.subject} name={subjectName(e.subject, labels)} compact />}
        </p>
      )}
      {e.deliveries.length === 0 ? (
        <p className="text-sm text-muted-foreground">No Channel was told: the Rule has no Recipients.</p>
      ) : (
        <ul aria-label="Deliveries" className="flex flex-col gap-1">
          {e.deliveries.map((d) => (
            <Delivery key={d.channel} d={d} now={now} />
          ))}
        </ul>
      )}
    </>
  )
}

/** Repeats of one Event as one row ("Phone bypassed AdGuard Home 42× to 15 addresses"), opening to a row for each. */
function GroupRow({ g, now, labels }: { g: EventGroup; now: number; labels: Record<string, string> }) {
  const [latest] = g.events
  const oldest = g.events[g.events.length - 1]
  const { tone, word } = deliveryWord(g.events.flatMap((e) => e.deliveries))
  return (
    <CollapsibleRow
      title={<EventText text={groupSummary(g)} subject={latest.subject} />}
      subtitle={
        <>
          {latest.kindLabel} · <TimeAgo iso={oldest.time} now={now} /> to <TimeAgo iso={latest.time} now={now} />
        </>
      }
      summary={<Status tone={tone} label={word} />}
    >
      <RowList>
        {g.events.map((e) => (
          <EventRow key={e.id} e={e} now={now} labels={labels} size="sm" />
        ))}
      </RowList>
    </CollapsibleRow>
  )
}

/** The Activity page: every Event, newest first, with what became of its message for each Channel. */
export function ActivityFeed() {
  const { range } = useTimeRange()
  const [params, setParams] = useSearchParams()
  const kind = params.get("kind") ?? ""
  const device = params.get("device") ?? ""
  const labels = useDeviceLabels()
  const rules = useQuery(notificationRulesQuery())
  const problemsOnly = params.get("problems") === "1"
  // The filter runs on the server, so it covers every Event of the range, not the newest page.
  // Show more asks for the next page by offset: one request never returns more than the API's page.
  const events = useInfiniteQuery(activityEventsQuery(range, { kind, device, problemsOnly, pageSize }))
  const setParam = (key: string, value: string) =>
    setParams(
      (prev) => {
        const next = new URLSearchParams(prev)
        if (value) next.set(key, value)
        else next.delete(key)
        return next
      },
      { replace: true },
    )
  const kinds = (rules.data ?? []).flatMap((r) => r.kinds)
  // The Rules that would record what the page shows. With all of them off, an empty page says nothing.
  const watching = (rules.data ?? []).filter((r) => !kind || r.kinds.some((k) => k.kind === kind))
  const off = watching.length > 0 && watching.every((r) => !r.enabled)
  const unable = watching.filter((r) => r.enabled && r.problem)
  // Grouped in the browser: the Events are already here, and the Needs attention list groups
  // the same Events with the same function. A group the loaded pages cut off counts what is loaded.
  // A page can repeat an Event that arrived while it was read, so each shows once.
  const loaded = [...new Map((events.data?.pages ?? []).flatMap((p) => p.events).map((e) => [e.id, e])).values()]
  const total = events.data?.pages[events.data.pages.length - 1]?.total ?? 0
  const groups = groupEvents(loaded)

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-2">
        <Select value={kind || "all"} onValueChange={(v) => setParam("kind", v === "all" ? "" : v)}>
          <SelectTrigger size="sm" className="w-56" aria-label="Kind of Event">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="all">All kinds of Event</SelectItem>
            {kinds.map((k) => (
              <SelectItem key={k.kind} value={k.kind}>
                {k.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <label className="flex items-center gap-2 text-sm">
          <Switch checked={problemsOnly} onCheckedChange={(on) => setParam("problems", on ? "1" : "")} aria-label="Problems only" />
          Problems only
        </label>
        {device && (
          <Badge variant="secondary" className="h-7 gap-2 pl-3">
            Device: <DeviceName mac={device} />
            <button type="button" aria-label="Show every Device" className="rounded-full p-0.5 hover:bg-background/60" onClick={() => setParam("device", "")}>
              <X />
            </button>
          </Badge>
        )}
      </div>
      <RefreshError what="the Activity" query={events} />
      {events.isPending ? (
        <SectionSkeleton rows={3} />
      ) : events.isLoadingError ? (
        <QueryError title="Couldn't load the Activity" error={events.error} />
      ) : groups.length === 0 ? (
        <EmptyState icon={BellRing} title="Nothing recorded">
          {off && (
            <p>
              {!kind ? "Every Rule is off" : watching.length === 1 ? `The Rule "${watching[0].name}" is off` : "Every Rule for this kind of Event is off"}
              , so Flowmon records nothing new here. Switch it on under{" "}
              <Link to="/notifications/rules" className="underline underline-offset-4">
                Rules
              </Link>
              .
            </p>
          )}
          {unable.map((r) => (
            <p key={r.id}>{`${r.name}: ${r.problem}`}</p>
          ))}
          <p>
            {kind || device || problemsOnly
              ? `No ${problemsOnly ? "problems" : "Events"} match these filters ${range.phrase}.`
              : `No Events ${range.phrase}.${off ? "" : " A new Device, Flows that stop or a Data Source that fails shows up here, with what was sent where."}`}
          </p>
        </EmptyState>
      ) : (
        <>
          <Refreshing loading={events.isPlaceholderData}>
            <RowList>
              {groups.map((g) =>
                g.events.length === 1 ? (
                  <EventRow key={g.events[0].id} e={g.events[0]} now={events.dataUpdatedAt} labels={labels} />
                ) : (
                  // Keyed by what it starts from, which new Events don't change, so an open group stays open.
                  <GroupRow key={`${g.key}:${g.events[g.events.length - 1].id}`} g={g} now={events.dataUpdatedAt} labels={labels} />
                ),
              )}
            </RowList>
          </Refreshing>
          <div className="flex items-center justify-between gap-3 text-sm text-muted-foreground">
            <span>
              {loaded.length} of {total}
              {problemsOnly && " problems"}
            </span>
            {events.hasNextPage && (
              <Button size="sm" variant="outline" disabled={events.isFetchingNextPage} onClick={() => void events.fetchNextPage()}>
                {events.isFetchingNextPage ? "Loading…" : "Show more"}
              </Button>
            )}
          </div>
          <FormError error={events.isFetchNextPageError ? events.error : null} />
        </>
      )}
    </div>
  )
}
