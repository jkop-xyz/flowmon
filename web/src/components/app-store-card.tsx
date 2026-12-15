import { useQuery } from "@tanstack/react-query"

import { QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { NamedStatus } from "@/components/status"
import { appStoreNames, fetchStatus } from "@/lib/api"

/** Which database the App Store is in, and whether it answers. */
export function AppStoreCard() {
  const query = useQuery({ queryKey: ["status"], queryFn: ({ signal }) => fetchStatus(signal), refetchInterval: 15_000 })
  const s = query.data?.appStore
  return (
    <Section
      title="App Store"
      description="Accounts, sessions, Host Labels and Service Names."
      hint={
        <>
          <p>Flows and the settings above are in the Flow Store, below.</p>
          {s?.driver && (
            <p>
              {s.driver === "sqlite" && "Kept in the data directory next to the Flow Store, and backed up with it. "}
              It was chosen at first-run setup or by <code className="font-mono">FLOWMON_DATABASE_URL</code>.
            </p>
          )}
        </>
      }
      className="text-sm"
    >
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isError ? (
        <QueryError title="Couldn't load the App Store's status" error={query.error} />
      ) : !s?.configured || !s.driver ? (
        <p className="text-muted-foreground">Not set up yet.</p>
      ) : (
        <>
          <div className="flex flex-wrap items-center gap-2">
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
    </Section>
  )
}
