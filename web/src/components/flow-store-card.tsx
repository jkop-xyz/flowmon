import { useQuery } from "@tanstack/react-query"
import { AlertTriangle, Download } from "lucide-react"

import { DeleteFlowData } from "@/components/delete-flow-data"
import { Meter, Stat, StatGrid } from "@/components/stat"
import { CollapsibleRow } from "@/components/collapsible-row"
import { QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Status } from "@/components/status"
import { useCan } from "@/hooks/use-can"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { flowStoreBackupURL, type FlowStoreInfo } from "@/lib/api"
import { formatBytes } from "@/lib/format"
import type { Tone } from "@/lib/status"
import { engineName } from "@/lib/stores"
import { flowStoreQuery, settingsQuery } from "@/lib/queries"

/** How big the Flow Store is and what the size cap did, as a row: size and days on its summary. It opens by itself while the cap is in the way. */
export function FlowStoreRow() {
  const query = useQuery(flowStoreQuery())
  const info = query.data
  const external = !!info?.location
  const state = info && flowStoreState(info, query.dataUpdatedAt)
  return (
    <CollapsibleRow
      id="flow-store"
      heading="h3"
      title="Flow Store"
      summary={
        info &&
        state && (
          <Status
            tone={state.tone}
            label={state.word ?? formatBytes(info.usedBytes)}
            detail={[engineName(info.engine), state.word ? formatBytes(info.usedBytes) : undefined, rawDaysText(info)].filter(Boolean).join(" · ")}
          />
        )
      }
      attention={query.isError || (!!state && state.tone !== "ok")}
      hint={
        <>
          <p>Exporters, Interfaces and the settings above are in one DuckDB file{external ? "" : " with the Flows"}.</p>
          {info && <FlowStoreNote info={info} />}
        </>
      }
    >
      <p className="text-sm text-muted-foreground">
        {info?.location ? `Raw Flows and Rollups are in ${info.location}.` : "Raw Flows, Rollups, Exporters and Interfaces."}
      </p>
      <RefreshError what="the Flow Store's status" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the Flow Store's status" error={query.error} />
      ) : (
        <FlowStoreDetails info={query.data} now={query.dataUpdatedAt} />
      )}
    </CollapsibleRow>
  )
}

const rawDaysText = (info: FlowStoreInfo) => (info.oldestRawDay ? `${info.rawDays} ${info.rawDays === 1 ? "day" : "days"}` : "no raw Flows yet")

/**
 * Whether the size cap is in the way: over it with nothing left to drop, or dropping raw days before
 * their retention ends. The cap drops a day at a time, so while it limits history it drops about daily.
 */
function flowStoreState(info: FlowStoreInfo, now: number): { tone: Tone; word?: string; capLimiting: boolean } {
  const capLimiting = info.cap?.lastDrop !== undefined && now - new Date(info.cap.lastDrop).getTime() < 1.1 * day
  if (info.cap?.over) return { tone: "failing", word: "Over its size cap", capLimiting }
  if (capLimiting) return { tone: "warning", word: "The size cap drops raw Flows", capLimiting }
  return { tone: "ok", capLimiting }
}

/** The Flow Store's backup as a row of its own, with Download a backup on the closed row. */
export function BackupRow() {
  const query = useQuery(flowStoreQuery())
  const canBackup = useCan("backup")
  const info = query.data
  const external = !!info?.location
  return (
    <CollapsibleRow
      id="backup"
      heading="h3"
      title="Backup"
      summary={<span className="text-sm text-muted-foreground">Of the Flow Store</span>}
      action={
        canBackup && (
          <Button asChild size="sm" variant="outline">
            <a href={flowStoreBackupURL} download>
              <Download />
              <span className="max-sm:sr-only">Download a backup</span>
            </a>
          </Button>
        )
      }
    >
      <p className="text-sm text-muted-foreground">A consistent copy of the Flow Store, taken while collection keeps running.</p>
      {info && (
        <>
          <p className="text-sm text-muted-foreground">
            It needs about {formatBytes(info.usedBytes)} free next to the Flow Store while it's taken, and can take a while to
            start downloading. To restore, stop Flowmon, replace{" "}
            <code className="font-mono text-ident break-all">{info.path}</code> with the downloaded file, delete{" "}
            <code className="font-mono text-ident break-all">{info.path}.wal</code> if it exists, and start Flowmon. Accounts,
            Host Labels and Service Names live in the App Store and are backed up separately.
            {external && (
              <>
                {" "}
                Raw Flows and Rollups are in {info.location}, not in this file: back them up with the engine's own backup.
              </>
            )}
          </p>
          <p className="text-sm text-muted-foreground">
            {info.backupToken ? (
              <>
                Scripts can download it with the token from <code className="font-mono text-ident">FLOWMON_BACKUP_TOKEN</code>:{" "}
                <code className="font-mono text-ident break-all">
                  curl -fH "Authorization: Bearer $TOKEN" -o flows.duckdb {window.location.origin}
                  {flowStoreBackupURL}
                </code>
              </>
            ) : (
              <>
                To back up from a script, set <code className="font-mono text-ident">FLOWMON_BACKUP_TOKEN</code> and send it as a
                bearer token.
              </>
            )}
          </p>
        </>
      )}
    </CollapsibleRow>
  )
}

/** What the size cap and the memory settings mean, behind the row's (i). */
function FlowStoreNote({ info }: { info: FlowStoreInfo }) {
  const external = !!info.location
  return (
    <p>
      {info.maxBytes > 0 ? (
        <>
          Capped by <code className="font-mono">FLOWMON_FLOW_STORE_MAX_GB</code>: past the cap, the oldest raw days are
          dropped first, then minute Rollups older than a day. Hour Rollups are never dropped.
        </>
      ) : (
        <>
          No size cap. Set <code className="font-mono">FLOWMON_FLOW_STORE_MAX_GB</code> to keep the Flow Store under a
          size by dropping the oldest raw days early.
        </>
      )}{" "}
      {!external && (
        <>
          Memory and threads are set by <code className="font-mono">FLOWMON_FLOW_STORE_MEMORY_LIMIT</code> and{" "}
          <code className="font-mono">FLOWMON_FLOW_STORE_THREADS</code>.
        </>
      )}
    </p>
  )
}

const dayFormat = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", timeZone: "UTC" })

/** "flows_20261115" → "raw Flows of Nov 15". */
function tableLabel(name: string): string {
  const m = /^(flows|rollup_minute)_(\d{4})(\d{2})(\d{2})$/.exec(name)
  if (!m) return name
  const day = dayFormat.format(Date.UTC(Number(m[2]), Number(m[3]) - 1, Number(m[4])))
  return `${m[1] === "flows" ? "raw Flows" : "minute Rollups"} of ${day}`
}

const day = 86_400_000

function FlowStoreDetails({ info, now }: { info: FlowStoreInfo; now: number }) {
  const canDelete = useCan("settings:write")
  const settings = useQuery(settingsQuery())
  const rawRetentionDays = settings.data ? Math.round(settings.data.retention.raw.seconds / 86400) : undefined
  const cap = info.cap
  const { capLimiting } = flowStoreState(info, now)
  const share = info.maxBytes > 0 ? Math.min(1, info.usedBytes / info.maxBytes) : 0
  // Flow Data in an external engine takes no file or memory of ours.
  const external = !!info.location

  return (
    <>
      {cap?.over && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertTitle>Over the size cap, with nothing that may be dropped now</AlertTitle>
          <AlertDescription>
            The size cap only drops raw Flows, DNS Queries and minute Rollups older than a day. A raw day goes about 3 hours
            after it ends, once no late Flow can reach it, and until then no minute Rollups go in its place. If this lasts
            longer, what's left takes more than <code className="font-mono">FLOWMON_FLOW_STORE_MAX_GB</code> allows, and the
            Flow Store keeps growing: raise the cap, or shorten the minute and hour Rollup retention.
          </AlertDescription>
        </Alert>
      )}
      {!cap?.over && capLimiting && cap && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>The size cap is dropping raw Flows before their retention ends</AlertTitle>
          <AlertDescription>
            <p>
              Raw Flows now reach back {info.rawDays} {info.rawDays === 1 ? "day" : "days"}
              {rawRetentionDays !== undefined && <> instead of {rawRetentionDays}</>}. Charts and top lists still cover the
              whole Rollup retention; the Flow Explorer and exact Top Remote IPs don't. Raise{" "}
              <code className="font-mono">FLOWMON_FLOW_STORE_MAX_GB</code> or shorten raw retention to stop this warning.
            </p>
            {cap.lastDrop && (
              <p className="mt-1">
                Last dropped <TimeAgo iso={cap.lastDrop} now={now} />: {cap.dropped.map(tableLabel).join(", ")}.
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
        {!external && (
          <Stat
            label="Files on disk"
            title="Space freed by dropped data is reused before the file grows, so the file can be larger than the data."
            value={formatBytes(info.fileBytes)}
          />
        )}
        <Stat
          label="Raw Flows"
          value={info.oldestRawDay ? `${info.rawDays} ${info.rawDays === 1 ? "day" : "days"}` : "none yet"}
          detail={info.oldestRawDay && <>since {dayFormat.format(new Date(info.oldestRawDay))}</>}
        />
        {!external && (
          <Stat
            label="Memory"
            title="DuckDB's memory and threads: FLOWMON_FLOW_STORE_MEMORY_LIMIT and FLOWMON_FLOW_STORE_THREADS."
            value={formatBytes(info.memoryBytes)}
            detail={
              <>
                of {info.memoryLimit}, {info.threads} {info.threads === 1 ? "thread" : "threads"}
              </>
            }
          />
        )}
      </StatGrid>
      {canDelete && <DeleteFlowData />}
    </>
  )
}
