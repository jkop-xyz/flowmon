import { Navigate, NavLink, Outlet, useLocation } from "react-router"

import { AuditLogCard } from "@/components/audit-log-card"
import { Diagnostics } from "@/components/diagnostics"
import { AppStoreRow } from "@/components/app-store-card"
import { RowList } from "@/components/collapsible-row"
import { BackupRow, FlowStoreRow } from "@/components/flow-store-card"
import { LogStoreRow } from "@/components/log-store-card"
import { StorageEnginesRow } from "@/components/storage-engines-card"
import { GeoIPRows } from "@/components/geoip-settings"
import { SSOSettingsCard } from "@/components/sso-settings"
import { UsersCard } from "@/components/users-card"
import { useCan } from "@/hooks/use-can"
import { Page } from "@/components/page"
import { settingsPages } from "@/lib/navigation"
import { cn } from "@/lib/utils"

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
  return (
    <RowList>
      <GeoIPRows />
    </RowList>
  )
}
