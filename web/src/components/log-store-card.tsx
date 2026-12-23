import { useQuery } from "@tanstack/react-query"
import { AlertTriangle } from "lucide-react"

import { LogRetentionForm } from "@/components/collection-settings"
import { DeleteOldLines, DeleteSourceLines } from "@/components/delete-lines"
import { Link } from "@/components/link"
import { NamedSource } from "@/components/named"
import { Meter, Stat, StatGrid } from "@/components/stat"
import { CollapsibleRow } from "@/components/collapsible-row"
import { QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Status } from "@/components/status"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { type LogStoreInfo } from "@/lib/api"
import { formatBytes } from "@/lib/format"
import { flowmonSource, lineCount } from "@/lib/logs"
import type { Tone } from "@/lib/status"
import { useCan } from "@/hooks/use-can"
import { engineName } from "@/lib/stores"
import { logStoreQuery, logStoreSizesQuery } from "@/lib/queries"
import { ResponsiveTable } from "@/components/responsive-table"
import { SourceRetention } from "@/components/source-retention"

/** How big the Log Store is, what its disk budget did, and what each Data Source sent, as a row. It opens by itself when it needs a look. */
export function LogStoreRow() {
  const query = useQuery(logStoreQuery())
  const mayRead = useCan("logs:read")
  const canDelete = useCan("sources:write") && mayRead
  const info = query.data
  const state = info && logStoreState(info)
  return (
    <CollapsibleRow
      id="log-store"
      heading="h3"
      title="Log Store"
      summary={
        info &&
        state && (
          <Status
            tone={state.tone}
            label={state.word ?? engineName(info.engine)}
            detail={[state.word ? engineName(info.engine) : undefined, formatBytes(info.usedBytes), `${info.days} ${info.days === 1 ? "day" : "days"}`].filter(Boolean).join(" · ")}
          />
        )
      }
      attention={query.isError || (!!state && state.tone !== "ok")}
      hint={
        <>
          <p>A separate file means a burst of logs never slows down Flows.</p>
          {info && <LogStoreNote info={info} />}
        </>
      }
    >
      <p className="text-sm text-muted-foreground">
        Log Lines from your servers and apps, in a file of their own.
        {canDelete && (
          <>
            {" "}
            To delete only those that a search finds, use the{" "}
            <Link to="/logs" className="underline underline-offset-4">
              Logs page
            </Link>
            .
          </>
        )}
      </p>
      <RefreshError what="the Log Store's status" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the Log Store's status" error={query.error} />
      ) : (
        <LogStoreDetails info={query.data} now={query.dataUpdatedAt} canDelete={canDelete} />
      )}
    </CollapsibleRow>
  )
}

/** What needs a look: it can't be read or written, it is over its budget, or a Data Source had lines refused or failed. */
function logStoreState(info: LogStoreInfo): { tone: Tone; word?: string } {
  if (info.unavailable) return { tone: "failing", word: "Can't be read" }
  if (info.queue.retrying) return { tone: "failing", word: "Can't be written" }
  if (info.budget?.over) return { tone: "failing", word: "Over its disk budget" }
  if (info.sources.some((s) => s.failed > 0)) return { tone: "warning", word: "Lines failed" }
  if (info.sources.some((s) => s.refused > 0)) return { tone: "warning", word: "Lines refused" }
  return { tone: "ok" }
}

/** The retention, the disk budget and where the file is, behind the row's (i). */
function LogStoreNote({ info }: { info: LogStoreInfo }) {
  return (
    <p>
      Logs are kept {info.retentionDays} {info.retentionDays === 1 ? "day" : "days"}, set under{" "}
      <Link to={{ hash: "retention" }} className="underline underline-offset-4">
        Retention
      </Link>
      .{" "}
      {info.maxBytes > 0 ? (
        <>
          Capped by <code className="font-mono">FLOWMON_LOG_STORE_MAX_GB</code>: past the budget, the oldest day is dropped
          first. Today's logs are never dropped.
        </>
      ) : (
        <>
          No disk budget. Set <code className="font-mono">FLOWMON_LOG_STORE_MAX_GB</code> to keep the Log Store under a size
          by dropping the oldest days early.
        </>
      )}{" "}
      {info.path ? (
        <>
          The file is <code className="font-mono text-ident break-all">{info.path}</code>; back it up with the rest of the data
          volume.
        </>
      ) : (
        <>
          It is kept in <span className="font-medium text-foreground">{info.location}</span>; back it up there, not with the
          data volume.
        </>
      )}
    </p>
  )
}

const dayFormat = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", timeZone: "UTC" })
const day = 86_400_000

function LogStoreDetails({ info, now, canDelete }: { info: LogStoreInfo; now: number; canDelete: boolean }) {
  const budget = info.budget
  // The budget drops a day at a time, so while it limits history it drops about daily.
  const limiting = budget?.lastDrop !== undefined && now - new Date(budget.lastDrop).getTime() < 1.1 * day
  const sizes = useQuery(logStoreSizesQuery())
  const measured = sizes.data?.complete ? sizes.data.sources : undefined
  // Those that sent something since Flowmon started, and those that only have lines from before.
  const rows = [...info.sources, ...(measured ?? []).filter((m) => !info.sources.some((s) => s.source === m.source)).map((m) => ({ source: m.source, accepted: 0, refused: 0, failed: 0 }))]
  const ids = rows.map((s) => s.source)
  const stored = (source: string) => {
    if (!measured) return <span className="text-muted-foreground">{sizes.isLoadingError ? "unknown" : "…"}</span>
    const m = measured.find((x) => x.source === source)
    return <span title={lineCount(m?.lines ?? 0)}>{formatBytes(m?.bytes ?? 0)}</span>
  }
  // Flowmon's own lines can't be deleted.
  const bin = (source: string) => canDelete && source !== flowmonSource && <DeleteSourceLines source={source} seen={ids} />
  const share = info.maxBytes > 0 ? Math.min(1, info.usedBytes / info.maxBytes) : 0

  return (
    <>
      {(info.unavailable || info.queue.retrying) && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>The Log Store can't be {info.unavailable ? "read" : "written"}</AlertTitle>
          <AlertDescription>
            {info.queue.retrying ? (
              <>
                {info.queue.queued.toLocaleString()} lines wait in memory and are stored once it works again. When the write queue is
                full, log senders are told to retry later and keep their lines. Syslog over UDP can't be told and loses them.
              </>
            ) : (
              "Log senders are told to retry later and keep their lines."
            )}{" "}
            Admins can read Flowmon's own logs in Settings, Diagnostics, from memory.
            <span className="mt-1 block font-mono text-xs break-all">{info.queue.retrying ?? info.unavailable}</span>
          </AlertDescription>
        </Alert>
      )}
      {budget?.over && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>Over the disk budget, with nothing left that may be dropped</AlertTitle>
          <AlertDescription>
            The budget only drops whole days before today. Today's logs alone take more than{" "}
            <code className="font-mono">FLOWMON_LOG_STORE_MAX_GB</code> allows, so the Log Store keeps growing until the day
            ends. Raise the budget.
          </AlertDescription>
        </Alert>
      )}
      {!budget?.over && limiting && budget && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>The disk budget is dropping logs before their retention ends</AlertTitle>
          <AlertDescription>
            <p>
              Logs now reach back {info.days} {info.days === 1 ? "day" : "days"} instead of {info.retentionDays}. Raise{" "}
              <code className="font-mono">FLOWMON_LOG_STORE_MAX_GB</code> or shorten log retention to stop this warning.
            </p>
            {budget.lastDrop && (
              <p className="mt-1">
                Last dropped <TimeAgo iso={budget.lastDrop} now={now} />: {budget.dropped.map((d) => dayFormat.format(new Date(d))).join(", ")}.
              </p>
            )}
          </AlertDescription>
        </Alert>
      )}

      <StatGrid>
        <Stat
          label="Data"
          value={formatBytes(info.usedBytes)}
          detail={info.maxBytes > 0 && <>of {formatBytes(info.maxBytes)}</>}
          footer={info.maxBytes > 0 && <Meter share={share} />}
        />
        <Stat
          label="File on disk"
          title="Space freed by dropped days is reused before the file grows, so the file can be larger than the data."
          value={formatBytes(info.fileBytes)}
        />
        <Stat
          label="Logs"
          value={info.oldestDay ? `${info.days} ${info.days === 1 ? "day" : "days"}` : "none yet"}
          detail={info.oldestDay && <>since {dayFormat.format(new Date(info.oldestDay))}</>}
        />
        <Stat label="Engine" title="Where the Log Store keeps Log Lines." value={engineName(info.engine)} />
      </StatGrid>
      <LogRetentionForm />
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="text-sm font-medium">By Data Source</h3>
          {canDelete && ids.some((id) => id !== flowmonSource) && <DeleteOldLines seen={ids} />}
        </div>
        <RefreshError what="what each Data Source takes" query={sizes} />
        {rows.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Data Source has sent logs yet.</p>
        ) : (
          <ResponsiveTable
            label="Log lines by Data Source"
            rows={rows}
            rowKey={(s) => s.source}
            columns={[
              { id: "source", header: "Data Source", cell: (s) => <NamedSource id={s.source} among={ids} />, phone: "title" },
              {
                id: "stored",
                header: "Stored",
                numeric: true,
                th: { title: "About what its lines take of the Log Store's data." },
                cell: (s) => stored(s.source),
                phone: "value",
              },
              {
                id: "kept",
                header: "Kept for",
                numeric: true,
                th: { title: "How long its lines are kept." },
                cell: (s) => <SourceRetention source={s.source} among={ids} />,
                phone: "hidden",
              },
              {
                id: "accepted",
                header: "Accepted",
                numeric: true,
                th: { title: "Since Flowmon started." },
                cell: (s) => s.accepted.toLocaleString(),
                phone: { slot: "detail", cell: (s) => `${s.accepted.toLocaleString()} accepted` },
              },
              {
                id: "refused",
                header: "Refused",
                numeric: true,
                th: { title: "Since Flowmon started: turned away because the write queue was full; the sender retries." },
                cell: (s) => s.refused.toLocaleString(),
                phone: { slot: "detail", cell: (s) => s.refused > 0 && `${s.refused.toLocaleString()} refused` },
              },
              {
                id: "failed",
                header: "Failed",
                numeric: true,
                th: { title: "Since Flowmon started: accepted but the Log Store couldn't write them." },
                cell: (s) => s.failed.toLocaleString(),
                phone: { slot: "detail", cell: (s) => s.failed > 0 && `${s.failed.toLocaleString()} failed` },
              },
              ...(canDelete ? [{ id: "actions", header: <span className="sr-only">Actions</span>, th: { className: "w-0" }, cell: (s: LogStoreInfo["sources"][number]) => bin(s.source), phone: "hidden" as const }] : []),
            ]}
            open={(s) => ({
              controls: (
                <div className="flex items-center justify-between gap-2 text-sm">
                  <span>
                    Kept for <SourceRetention source={s.source} among={ids} />
                  </span>
                  {bin(s.source)}
                </div>
              ),
            })}
          />
        )}
        <p className="text-xs text-muted-foreground">
          Accepted, refused and failed count lines since Flowmon started. Write queue: {info.queue.queued.toLocaleString()} of {info.queue.capacity.toLocaleString()} lines waiting. When it's
          full, in lines or in memory, senders are told to retry later.
        </p>
      </div>
    </>
  )
}
