import { AlertTriangle } from "lucide-react"
import { Navigate, NavLink, Outlet, useLocation } from "react-router"

import { AuditLogCard } from "@/components/audit-log-card"
import { Diagnostics } from "@/components/diagnostics"
import { AppStoreRow } from "@/components/app-store-card"
import { RowList } from "@/components/collapsible-row"
import { BackupRow, FlowStoreRow } from "@/components/flow-store-card"
import { LogStoreRow } from "@/components/log-store-card"
import { StorageEnginesRow } from "@/components/storage-engines-card"
import { DBIPAttribution } from "@/components/geoip"
import { GeoIPSettings } from "@/components/geoip-settings"
import { SSOSettingsCard } from "@/components/sso-settings"
import { UsersCard } from "@/components/users-card"
import { useCan } from "@/hooks/use-can"
import { Page, QueryError, Section, SectionHeading, SectionSkeleton, TimeAgo } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { ResponsiveTable } from "@/components/responsive-table"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { type GeoIPDatabase, type GeoIPStatus } from "@/lib/api"
import { settingsPages } from "@/lib/navigation"
import { cn } from "@/lib/utils"
import { formatDateTime } from "@/lib/format"
import { sourceLabels, useGeoIP, usesDBIP } from "@/lib/geoip"

const kindLabels: Record<GeoIPDatabase["kind"], string> = { country: "Countries", asn: "ASN Owners" }

type SettingsLink = { to: string; title: string; detail?: string }

/** The pages of Settings, in groups. */
function useSettingsGroups(): { title: string; links: SettingsLink[] }[] {
  const canAdminUsers = useCan("users:admin")
  const canSeeSystemLogs = useCan("system:logs")
  const link = (to: keyof typeof settingsPages): SettingsLink => ({ to, title: settingsPages[to] })
  return [
    { title: "Network", links: (["local-networks", "internet-line", "public-url", "service-names", "geoip"] as const).map(link) },
    { title: "Storage", links: (["retention", "stores"] as const).map(link) },
    ...(canAdminUsers ? [{ title: "Access", links: (["users", "sso", "audit"] as const).map(link) }] : []),
    ...(canSeeSystemLogs ? [{ title: "System", links: [link("diagnostics")] }] : []),
  ]
}

/**
 * Settings: a menu of its pages beside the one open. It sits against the app's sidebar,
 * not centred, so the menu stays where it is and the open page has the room to its right.
 */
export function SettingsLayout() {
  const groups = useSettingsGroups()
  const { search } = useLocation()
  return (
    <Page className="mx-0">
      <div className="grid items-start gap-6 lg:grid-cols-[13rem_minmax(0,1fr)]">
        <nav aria-label="Settings" className="flex flex-col gap-4 lg:sticky lg:top-4">
          {groups.map((g) => (
            <div key={g.title} className="flex flex-col gap-1">
              <h2 className="px-2.5 text-xs font-semibold tracking-wide text-muted-foreground uppercase">{g.title}</h2>
              <div className="flex flex-wrap gap-1 lg:flex-col">
                {g.links.map((l) => (
                  <NavLink
                    key={l.to}
                    to={{ pathname: l.to, search }}
                    className={({ isActive }) =>
                      cn(
                        "flex items-center justify-between gap-3 rounded-md px-2.5 py-1.5 text-sm hover:bg-muted",
                        isActive && "bg-accent font-medium hover:bg-accent",
                      )
                    }
                  >
                    {l.title}
                    {l.detail && (
                      <span className="min-w-5 rounded-full bg-foreground/10 px-1.5 text-center text-xs font-medium text-foreground tabular-nums">
                        {l.detail}
                      </span>
                    )}
                  </NavLink>
                ))}
              </div>
            </div>
          ))}
        </nav>
        <div className="flex min-w-0 flex-col gap-6">
          <Outlet />
        </div>
      </div>
    </Page>
  )
}

export function StoresSettings() {
  // Connections show hosts and users, so only those who may change settings see them.
  const canConnect = useCan("settings:write")
  return (
    <RowList>
      <AppStoreRow />
      <FlowStoreRow />
      <BackupRow />
      <LogStoreRow />
      {canConnect && <StorageEnginesRow />}
    </RowList>
  )
}

/** Users are for admins; anyone else who opens the address lands on Settings. */
export function UsersSettings() {
  const allowed = useCan("users:admin")
  return allowed ? <UsersCard /> : <Navigate to="/settings" replace />
}

export function SSOSettings() {
  const allowed = useCan("users:admin")
  return allowed ? <SSOSettingsCard /> : <Navigate to="/settings" replace />
}

/** Flowmon's own logs are for Admins (`system:logs`); anyone else who opens the address lands on Settings. */
export function DiagnosticsSettings() {
  const allowed = useCan("system:logs")
  return allowed ? <Diagnostics /> : <Navigate to="/settings" replace />
}

export function AuditSettings() {
  const allowed = useCan("users:admin")
  return allowed ? <AuditLogCard /> : <Navigate to="/settings" replace />
}

export function GeoIPCard() {
  const query = useGeoIP()
  return (
    <Section
      title="GeoIP databases"
      description="Each Remote IP's country and ASN Owner are looked up when its Flow is stored, and kept with it."
      className="gap-6"
    >
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isError ? (
        <QueryError title="Couldn't load the GeoIP status" error={query.error} />
      ) : (
        <GeoIPDetails status={query.data} now={query.dataUpdatedAt} />
      )}
    </Section>
  )
}

function GeoIPDetails({ status, now }: { status: GeoIPStatus; now: number }) {
  const problems = status.databases.filter((d) => d.error)
  return (
    <>
      <ResponsiveTable
        label="GeoIP databases"
        rows={status.databases}
        rowKey={(d) => d.kind}
        listRow={(d) => ({
          title: kindLabels[d.kind],
          value: d.source ? sourceLabels[d.source] : <Badge variant="warning">Not loaded</Badge>,
          detail: d.source ? (
            <>
              <span className="font-mono">{d.type}</span>
              {d.builtAt && (
                <>
                  {" · built "}
                  <TimeAgo iso={d.builtAt} now={now} />
                </>
              )}
              {d.updatedAt && (
                <>
                  {" · updated "}
                  <TimeAgo iso={d.updatedAt} now={now} />
                </>
              )}
            </>
          ) : undefined,
        })}
        head={
          <TableRow>
            <TableHead>Data</TableHead>
            <TableHead>Source</TableHead>
            <TableHead>Database</TableHead>
            <TableHead>Built</TableHead>
            <TableHead>Updated</TableHead>
          </TableRow>
        }
      >
        {status.databases.map((d) => (
          <TableRow key={d.kind}>
            <TableCell className="font-medium">{kindLabels[d.kind]}</TableCell>
            {d.source ? (
              <>
                <TableCell>
                  <Badge variant="secondary">{sourceLabels[d.source]}</Badge>
                </TableCell>
                <TableCell>
                  <span className="font-mono text-ident" title={d.path}>
                    {d.type}
                  </span>
                </TableCell>
                <TableCell>{d.builtAt && <TimeAgo iso={d.builtAt} now={now} />}</TableCell>
                <TableCell>{d.updatedAt && <TimeAgo iso={d.updatedAt} now={now} />}</TableCell>
              </>
            ) : (
              <TableCell colSpan={4}>
                <Badge variant="warning">Not loaded</Badge>
              </TableCell>
            )}
          </TableRow>
        ))}
      </ResponsiveTable>

      {problems.map((d) => (
        <Alert key={d.kind} variant="warning">
          <AlertTriangle />
          <AlertTitle>{kindLabels[d.kind]}: the last update failed</AlertTitle>
          <AlertDescription>
            <p>{d.error}</p>
            {d.lastAttempt && (
              <p>
                Last tried {formatDateTime(d.lastAttempt)}. Flowmon tries again every few hours, or now with Check now.
              </p>
            )}
          </AlertDescription>
        </Alert>
      ))}
      {status.warnings.length > 0 && (
        <Alert variant="warning">
          <AlertTriangle />
          <AlertTitle>Some files in {status.dir} were ignored</AlertTitle>
          <AlertDescription>
            <ul className="list-disc pl-4">
              {status.warnings.map((w) => (
                <li key={w}>{w}</li>
              ))}
            </ul>
          </AlertDescription>
        </Alert>
      )}

      <GeoIPSettings status={status} />

      <Section>
        <SectionHeading title="Where the databases come from" />
        <ol className="flex list-decimal flex-col gap-1 pl-5 text-sm text-muted-foreground">
          <li>
            MMDB files you put in <code className="font-mono text-ident text-foreground">{status.dir}</code> (country,
            city or ASN databases from MaxMind or DB-IP). They are picked up within the hour and never replaced.
          </li>
          <li>
            MaxMind GeoLite2, downloaded weekly with the account above. {status.maxMindConfigured ? "Set." : "Not set."}
          </li>
          <li>DB-IP Lite, downloaded weekly without an account. Slightly less detailed than GeoLite2.</li>
        </ol>
        <p className="text-sm text-muted-foreground">
          A new database applies to Flows from then on; stored Flows keep what was known when they arrived.
        </p>
        {usesDBIP(status) && (
          <p className="text-sm text-muted-foreground">
            DB-IP Lite data is licensed under CC BY 4.0: <DBIPAttribution />.
          </p>
        )}
      </Section>
    </>
  )
}
