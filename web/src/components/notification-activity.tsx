import { useQuery } from "@tanstack/react-query"
import { BellRing, CircleAlert, CircleCheck, CircleDashed, CircleSlash, X } from "lucide-react"
import { useState } from "react"
import { Link, useSearchParams } from "react-router"

import { MuteButton } from "@/components/notification-mute"
import { EmptyState, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import {
  fetchNotificationEvents,
  fetchNotificationRules,
  type NotificationDelivery,
  type NotificationEvent,
} from "@/lib/api"
import { useDeviceLabels } from "@/lib/devices"
import { muteEnds, useMutes } from "@/lib/mutes"
import { resolveRange, useTimeRange } from "@/lib/time-range"

const pageSize = 50
const macPattern = /^([0-9a-f]{2}:){5}[0-9a-f]{2}$/

/** What an Event is about, for people: a Device's label, or the MAC; "Flows" for collection. */
function subjectName(subject: string, labels: Record<string, string>) {
  if (subject === "collection") return "Flows"
  return labels[subject] ?? subject
}

const reasons: Record<string, string> = {
  muted: "muted",
  cooldown: "repeated within the Rule's cooldown",
  learning: "still learning what is normal",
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
          {d.error ? <span className="break-words text-destructive">: {d.error}</span> : null}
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
          {d.error ? <span className="break-words text-destructive">; last try failed: {d.error}</span> : null}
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

function EventRow({ e, now, labels }: { e: NotificationEvent; now: number; labels: Record<string, string> }) {
  const [params, setParams] = useSearchParams()
  const mutes = useMutes()
  const isDevice = macPattern.test(e.subject)
  const name = subjectName(e.subject, labels)
  const muted = mutes[e.subject]
  // A Device's own link reads as its name, as the row did before Events had links.
  const namedLink = isDevice && e.link?.label === "Device"
  const filterTo = () =>
    setParams((prev) => {
      const next = new URLSearchParams(prev)
      next.set("device", e.subject)
      return next
    })
  return (
    <li className="flex flex-col gap-2 rounded-xl border bg-card p-4 text-card-foreground">
      <div className="flex flex-wrap items-start gap-x-3 gap-y-1">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{e.title}</span>
            <Badge variant="secondary">{e.kindLabel}</Badge>
            {muted && (
              <Badge variant="outline" title={`Muted ${muteEnds(muted)}`}>
                Muted
              </Badge>
            )}
          </div>
          <p className="text-sm text-muted-foreground">
            <TimeAgo iso={e.time} now={now} />
            {e.link && (
              <>
                {" · "}
                <Link to={e.link.path} className="underline underline-offset-4">
                  {namedLink ? name : e.link.label}
                </Link>
              </>
            )}
            {e.moreLinks?.map((l) => (
              <span key={l.path}>
                {" · "}
                <Link to={l.path} className="underline underline-offset-4">
                  {l.label}
                </Link>
              </span>
            ))}
            {isDevice && (
              <>
                {!namedLink && (
                  <>
                    {" · "}
                    {name}
                  </>
                )}
                {params.get("device") !== e.subject && (
                  <button type="button" className="ml-2 underline underline-offset-4 hover:text-foreground" onClick={filterTo}>
                    Only this Device
                  </button>
                )}
              </>
            )}
          </p>
        </div>
        {isDevice && <MuteButton subject={e.subject} name={name} compact />}
      </div>
      <p className="whitespace-pre-line break-words text-sm">{e.body}</p>
      {e.note && <p className="break-words text-sm text-warning-foreground">{e.note}</p>}
      {e.deliveries.length === 0 ? (
        <p className="text-sm text-muted-foreground">No Channel was told: the Rule has no Recipients.</p>
      ) : (
        <ul className="flex flex-col gap-1">
          {e.deliveries.map((d) => (
            <Delivery key={d.channel} d={d} now={now} />
          ))}
        </ul>
      )}
    </li>
  )
}

/** The Activity tab: every Event, newest first, with what became of its message for each Channel. */
export function ActivityTab() {
  const { range } = useTimeRange()
  const [params, setParams] = useSearchParams()
  const kind = params.get("kind") ?? ""
  const device = params.get("device") ?? ""
  const [limit, setLimit] = useState(pageSize)
  const labels = useDeviceLabels()
  const rules = useQuery({ queryKey: ["notification-rules"], queryFn: ({ signal }) => fetchNotificationRules(signal), staleTime: 60_000 })
  const events = useQuery({
    queryKey: ["notification-events", range.value, kind, device, limit],
    queryFn: ({ signal }) => {
      const { from, to } = resolveRange(range)
      return fetchNotificationEvents({ kind, subject: device, from: from.toISOString(), to: new Date(to.getTime() + 60_000).toISOString(), limit }, signal)
    },
    refetchInterval: 30_000,
    placeholderData: (previous) => previous,
  })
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
        {device && (
          <Badge variant="secondary" className="h-7 gap-2 pl-3">
            Device: {subjectName(device, labels)}
            <button type="button" aria-label="Show every Device" className="rounded-full p-0.5 hover:bg-background/60" onClick={() => setParam("device", "")}>
              <X />
            </button>
          </Badge>
        )}
      </div>
      {events.isPending ? (
        <SectionSkeleton rows={3} />
      ) : events.isError ? (
        <QueryError title="Couldn't load the Activity" error={events.error} />
      ) : events.data.events.length === 0 ? (
        <EmptyState icon={BellRing} title="Nothing recorded">
          <p>
            {kind || device
              ? `No Events match these filters ${range.phrase}.`
              : `No Events ${range.phrase}. A new Device, Flows that stop or a Data Source that fails shows up here, with what was sent where.`}
          </p>
        </EmptyState>
      ) : (
        <>
          <ul className="flex flex-col gap-3">
            {events.data.events.map((e) => (
              <EventRow key={e.id} e={e} now={events.dataUpdatedAt} labels={labels} />
            ))}
          </ul>
          <div className="flex items-center justify-between gap-3 text-sm text-muted-foreground">
            <span>
              {events.data.events.length} of {events.data.total}
            </span>
            {events.data.events.length < events.data.total && (
              <Button size="sm" variant="outline" onClick={() => setLimit(limit + pageSize)}>
                Show more
              </Button>
            )}
          </div>
        </>
      )}
    </div>
  )
}
