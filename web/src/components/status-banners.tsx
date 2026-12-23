import { useQuery, useQueryClient } from "@tanstack/react-query"
import { DatabaseZap, HardDrive, ShieldQuestion, Unplug, WifiOff } from "lucide-react"
import { useState } from "react"
import { useLocation } from "react-router"

import { Link } from "@/components/link"
import { pageWidth, TimeAgo } from "@/components/page"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { useConnection } from "@/hooks/use-connection"
import { cn } from "@/lib/utils"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { type AppStoreStatus, type CollectionStatus, type FlowStoreCapStatus } from "@/lib/api"
import { ofKind, useAttention, type AttentionItem } from "@/lib/attention"
import { clockTime, formatBytes, formatSeconds } from "@/lib/format"
import { statusQuery } from "@/lib/queries"

/** Warnings above the pages: the App Store is down, Flows stopped arriving, the Flow Store outgrew its cap, the Log Store takes no lines, or a router waits for approval (on Sources). */
export function StatusBanners() {
  const query = useQuery(statusQuery())
  const { appStore, collection, flowStore, logStore } = query.data ?? {}
  const now = query.dataUpdatedAt
  const waiting = ofKind(useAttention(), "exporter-waiting")
  const { pathname } = useLocation()
  // The Overview says the same in its Needs attention block (with the Approve button for a waiting router).
  const onOverview = pathname === "/"
  // A waiting router shows on Sources, where it is approved; the Overview has it in Needs attention,
  // and the sidebar's Sources badge counts it on every other page.
  const onSources = pathname === "/sources"
  const { lastOkAt, unreachable } = useConnection()
  return (
    <>
      {unreachable && <ConnectionBanner lastOkAt={lastOkAt} />}
      {waiting.length > 0 && onSources && <WaitingBanner waiting={waiting} />}
      {collection?.quiet && !onOverview && <QuietBanner c={collection} now={now} />}
      {appStore?.configured && !appStore.available && <AppStoreBanner store={appStore} now={now} />}
      {flowStore?.overCap && <OverCapBanner s={flowStore} />}
      {logStore?.retrying && <LogStoreBanner />}
    </>
  )
}

/** The browser can't reach Flowmon: a restart, a network drop or a proxy. The page keeps its last data and retries by itself. */
function ConnectionBanner({ lastOkAt }: { lastOkAt: number }) {
  const client = useQueryClient()
  const [trying, setTrying] = useState(false)
  const tryNow = async () => {
    setTrying(true)
    try {
      await client.refetchQueries({ type: "active" })
    } finally {
      setTrying(false)
    }
  }
  return (
    // Not role="alert": the connection pill's status line already says it, once.
    <Alert role="region" aria-label="Connection" variant="warning" className={cn("mx-auto mb-6", pageWidth)}>
      <WifiOff />
      <AlertTitle>Can't reach Flowmon</AlertTitle>
      <AlertDescription>
        <p>
          The figures below are from {clockTime(lastOkAt)}. This happens while Flowmon restarts, for example for an upgrade.
          The page keeps trying and updates by itself as soon as Flowmon answers.
        </p>
        <Button size="sm" variant="outline" className="mt-2" disabled={trying} onClick={() => void tryNow()}>
          Try now
        </Button>
      </AlertDescription>
    </Alert>
  )
}

/** A router Flowmon drops Flows from until someone approves it. People who can approve get a link to do it. */
function WaitingBanner({ waiting }: { waiting: Extract<AttentionItem, { kind: "exporter-waiting" }>[] }) {
  const canApprove = useCan("exporters:write")
  const [first] = waiting
  return (
    <Alert variant="warning" className={cn("mx-auto mb-6", pageWidth)}>
      <ShieldQuestion />
      <AlertTitle>
        {waiting.length === 1
          ? `${first.subject} is waiting for approval`
          : `${waiting.length} routers are waiting for approval`}
      </AlertTitle>
      <AlertDescription>
        <p>
          {waiting.length === 1 ? "Its" : "Their"} Flows are dropped until {canApprove ? "you approve" : "an administrator approves"}{" "}
          {waiting.length === 1 ? "it" : "them"}.{" "}
          <Link to={first.href} className="font-medium underline underline-offset-4">
            {canApprove ? "Review" : "See"}
          </Link>
        </p>
      </AlertDescription>
    </Alert>
  )
}

function QuietBanner({ c, now }: { c: CollectionStatus; now: number }) {
  const canSeeSystemLogs = useCan("system:logs")
  return (
    <Alert variant="warning" className={cn("mx-auto mb-6", pageWidth)}>
      <Unplug />
      <AlertTitle>No Flows are arriving</AlertTitle>
      <AlertDescription>
        <p>
          {c.lastFlow ? (
            <>
              The last Flows arrived <TimeAgo iso={c.lastFlow} now={now} />
              {c.lastFlowFrom && <> from {c.lastFlowFrom}</>}.
            </>
          ) : (
            <>No Flows have arrived since Flowmon started.</>
          )}{" "}
          Check that the router still exports to this host and that no firewall blocks the port. The{" "}
          <Link to="/sources" className="underline underline-offset-4">
            Sources
          </Link>{" "}
          page shows what arrives.
          {canSeeSystemLogs && (
            <>
              {" "}
              <Link to="/settings/diagnostics" className="underline underline-offset-4">
                Settings, Diagnostics
              </Link>{" "}
              shows what the collector saw.
            </>
          )}{" "}
          This warning appears after {formatSeconds(c.warnAfterSeconds)} without Flows
          (FLOWMON_NO_FLOWS_WARNING).
        </p>
      </AlertDescription>
    </Alert>
  )
}

function AppStoreBanner({ store, now }: { store: AppStoreStatus; now: number }) {
  const name = store.driver === "postgres" ? "Postgres" : "the App Store database"
  return (
    <Alert variant="warning" className={cn("mx-auto mb-6", pageWidth)}>
      <DatabaseZap />
      <AlertTitle>The App Store isn't answering</AlertTitle>
      <AlertDescription>
        <p>
          Flowmon lost its connection to {name}
          {store.since && (
            <>
              {" "}
              <TimeAgo iso={store.since} now={now} />
            </>
          )}
          . Flows are still collected and every chart works. Host Labels, Service Names and account changes can't be saved
          until it's back, and new logins have to wait.
        </p>
        {store.error && <p className="mt-1 font-mono text-ident break-all">{store.error}</p>}
      </AlertDescription>
    </Alert>
  )
}

function OverCapBanner({ s }: { s: FlowStoreCapStatus }) {
  return (
    <Alert variant="warning" className={cn("mx-auto mb-6", pageWidth)}>
      <HardDrive />
      <AlertTitle>The Flow Store is over its size cap</AlertTitle>
      <AlertDescription>
        <p>
          It takes {formatBytes(s.usedBytes)} of the {formatBytes(s.maxBytes)} FLOWMON_FLOW_STORE_MAX_GB allows, and
          nothing more may be dropped now. A raw day goes about 3 hours after it ends; if this lasts longer, the Flow Store
          keeps growing. See the{" "}
          <Link to="/settings#flow-store" className="underline underline-offset-4">
            Flow Store
          </Link>{" "}
          row under Settings, Storage.
        </p>
      </AlertDescription>
    </Alert>
  )
}

/** The Log Store's engine is away: new lines wait in memory and no new ones show in Logs. */
function LogStoreBanner() {
  return (
    <Alert variant="warning" className={cn("mx-auto mb-6", pageWidth)}>
      <DatabaseZap />
      <AlertTitle>The Log Store isn't taking log lines</AlertTitle>
      <AlertDescription>
        <p>
          New lines wait in memory and are stored once it does. See the{" "}
          <Link to="/settings#log-store" className="underline underline-offset-4">
            Log Store
          </Link>{" "}
          row under Settings, Storage, for the reason.
        </p>
      </AlertDescription>
    </Alert>
  )
}
