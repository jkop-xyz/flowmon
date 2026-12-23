import { useQuery } from "@tanstack/react-query"

import { CollapsibleRow } from "@/components/collapsible-row"
import { QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { NamedStatus, Status } from "@/components/status"
import { appStoreNames } from "@/lib/api"
import { statusQuery } from "@/lib/queries"

/** Which database the App Store is in, and whether it answers. */
export function AppStoreRow() {
  const query = useQuery(statusQuery())
  const s = query.data?.appStore
  return (
    <CollapsibleRow
      id="app-store"
      heading="h3"
      title="App Store"
      summary={
        s?.driver && (
          <Status tone={s.available ? "ok" : "failing"} label={appStoreNames[s.driver]} detail={s.available ? "Answering" : "Not answering"} />
        )
      }
      attention={!!s?.configured && !!s.driver && !s.available}
      hint={
        <>
          <p>Flows and the settings above are in the Flow Store.</p>
          {s?.driver && (
            <p>
              {s.driver === "sqlite" && "Kept in the data directory next to the Flow Store, and backed up with it. "}
              It was chosen at first-run setup or by <code className="font-mono">FLOWMON_DATABASE_URL</code>.
            </p>
          )}
        </>
      }
    >
      <p className="text-sm text-muted-foreground">Accounts, sessions, Host Labels and Service Names.</p>
      <RefreshError what="the App Store's status" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the App Store's status" error={query.error} />
      ) : !s?.configured || !s.driver ? (
        <p className="text-sm text-muted-foreground">Not set up yet.</p>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2 text-sm">
            <span className="font-medium">{appStoreNames[s.driver]}</span>
            {s.available ? (
              <NamedStatus status="healthy" />
            ) : (
              <NamedStatus
                status="failing"
                detail={s.since && <>since <TimeAgo iso={s.since} now={query.dataUpdatedAt} /></>}
              />
            )}
          </div>
          {s.location && <code className="font-mono text-ident break-all text-muted-foreground">{s.location}</code>}
          {s.driver !== "sqlite" && (
            <p className="text-xs text-muted-foreground">
              Back it up with your PostgreSQL backups: the Flow Store backup doesn't include it.
            </p>
          )}
        </>
      )}
    </CollapsibleRow>
  )
}
