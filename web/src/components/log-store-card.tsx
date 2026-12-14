import { useQuery } from "@tanstack/react-query"
import { AlertTriangle, ScrollText } from "lucide-react"
import { Link } from "react-router"

import { QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { fetchLogStore, type LogStoreInfo } from "@/lib/api"
import { formatBytes } from "@/lib/format"
import { engineName } from "@/lib/stores"

/** How big the Log Store is, what its disk budget did, and what each Data Source sent. */
export function LogStoreCard() {
  const query = useQuery({ queryKey: ["log-store"], queryFn: ({ signal }) => fetchLogStore(signal), refetchInterval: 30_000 })
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          <ScrollText className="size-4" />
          Log Store
        </CardTitle>
        <CardDescription>
          Log Lines from your servers and apps, in a file of their own so a burst of logs never slows down Flows.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-6">
        {query.isPending ? (
          <SectionSkeleton rows={3} />
        ) : query.isError ? (
          <QueryError title="Couldn't load the Log Store's status" error={query.error} />
        ) : (
          <LogStoreDetails info={query.data} now={query.dataUpdatedAt} />
        )}
      </CardContent>
    </Card>
  )
}

const dayFormat = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", timeZone: "UTC" })
const day = 86_400_000

function LogStoreDetails({ info, now }: { info: LogStoreInfo; now: number }) {
  const budget = info.budget
  // The budget drops a day at a time, so while it limits history it drops about daily.
  const limiting = budget?.lastDrop !== undefined && now - new Date(budget.lastDrop).getTime() < 1.1 * day
  const share = info.maxBytes > 0 ? Math.min(1, info.usedBytes / info.maxBytes) : 0

  return (
    <>
      {info.unavailable && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>The Log Store can't be read</AlertTitle>
          <AlertDescription>
            Log senders are told to retry later and keep their lines. Admins can read Flowmon's own logs on System logs, from memory.
            <span className="mt-1 block font-mono text-xs break-all">{info.unavailable}</span>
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

      <dl className="grid grid-cols-2 gap-x-6 gap-y-4 text-sm sm:grid-cols-4">
        <Stat label="Data">
          {formatBytes(info.usedBytes)}
          {info.maxBytes > 0 && <span className="text-muted-foreground"> of {formatBytes(info.maxBytes)}</span>}
          {info.maxBytes > 0 && (
            <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden>
              <div
                className={`h-full rounded-full ${share >= 1 ? "bg-destructive" : share > 0.9 ? "bg-warning" : "bg-primary"}`}
                style={{ width: `${share * 100}%` }}
              />
            </div>
          )}
        </Stat>
        <Stat
          label="File on disk"
          title="Space freed by dropped days is reused before the file grows, so the file can be larger than the data."
        >
          {formatBytes(info.fileBytes)}
        </Stat>
        <Stat label="Logs">
          {info.oldestDay ? (
            <>
              {info.days} {info.days === 1 ? "day" : "days"}
              <span className="text-muted-foreground"> since {dayFormat.format(new Date(info.oldestDay))}</span>
            </>
          ) : (
            "none yet"
          )}
        </Stat>
        <Stat label="Engine" title="Where the Log Store keeps Log Lines.">
          {engineName(info.engine)}
        </Stat>
      </dl>
      <p className="text-xs text-muted-foreground">
        Logs are kept {info.retentionDays} {info.retentionDays === 1 ? "day" : "days"}, set under{" "}
        <Link to="/settings/retention" className="underline underline-offset-4">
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

      <div className="flex flex-col gap-2">
        <h3 className="text-sm font-medium">Since Flowmon started</h3>
        {info.sources.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Data Source has sent logs yet.</p>
        ) : (
          <table className="w-full text-sm tabular-nums">
            <thead className="text-xs text-muted-foreground">
              <tr>
                <th className="py-1 text-left font-normal">Data Source</th>
                <th className="py-1 text-right font-normal">Accepted</th>
                <th className="py-1 text-right font-normal" title="Turned away because the write queue was full; the sender retries.">
                  Refused
                </th>
                <th className="py-1 text-right font-normal" title="Accepted but the Log Store couldn't write them.">
                  Failed
                </th>
              </tr>
            </thead>
            <tbody>
              {info.sources.map((s) => (
                <tr key={s.source} className="border-t">
                  <td className="py-1 font-mono text-ident">{s.source}</td>
                  <td className="py-1 text-right">{s.accepted.toLocaleString()}</td>
                  <td className="py-1 text-right">{s.refused.toLocaleString()}</td>
                  <td className="py-1 text-right">{s.failed.toLocaleString()}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <p className="text-xs text-muted-foreground">
          Write queue: {info.queue.queued.toLocaleString()} of {info.queue.capacity.toLocaleString()} lines waiting. When it's
          full, senders are told to retry later.
        </p>
      </div>
    </>
  )
}

function Stat({ label, title, children }: { label: string; title?: string; children: React.ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col" title={title}>
      <dt className="text-xs text-muted-foreground">{label}</dt>
      <dd className="tabular-nums">{children}</dd>
    </div>
  )
}
