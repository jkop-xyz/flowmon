import { useQuery } from "@tanstack/react-query"
import { useEffect, type ReactNode } from "react"
import { Navigate, useLocation } from "react-router"

import { AppStoreRow } from "@/components/app-store-card"
import { AuditLogCard } from "@/components/audit-log-card"
import { LinkRow, RowList } from "@/components/collapsible-row"
import {
  InternetLineRow,
  LocalNetworksRow,
  PublicURLRow,
  RetentionRow,
  SettingValue,
} from "@/components/collection-settings"
import { Diagnostics } from "@/components/diagnostics"
import { BackupRow, FlowStoreRow } from "@/components/flow-store-card"
import { GeoIPRows } from "@/components/geoip-settings"
import { LogStoreRow } from "@/components/log-store-card"
import { Page, Section, TimeAgo } from "@/components/page"
import { ServiceNamesRow } from "@/components/service-names-card"
import { SSOSettingsRow } from "@/components/sso-settings"
import { StorageEnginesRow } from "@/components/storage-engines-card"
import { Status } from "@/components/status"
import { UsersCard } from "@/components/users-card"
import { useCan, useSession } from "@/hooks/use-can"
import { fetchLastAuditChange } from "@/lib/audit"
import { levelSummary, useSystemLogLevel } from "@/lib/system-logs"
import { fetchUsers } from "@/lib/users"

/**
 * Settings: one page of rows in groups, each row closed with its current value. Users, the Audit log
 * and Diagnostics are pages of their own, reached from link rows. A link to a row's anchor, which
 * every old /settings/<section> address redirects to, opens it, scrolls to it and focuses its heading.
 */
export function SettingsPage() {
  const session = useSession()
  const canConnect = useCan("settings:write")
  const canAdminUsers = useCan("users:admin")
  const canSeeSystemLogs = useCan("system:logs")
  useArrival(session !== undefined)
  return (
    <Page narrow className="max-w-4xl">
      <Group title="Network">
        <LocalNetworksRow />
        <InternetLineRow />
        <PublicURLRow />
        <ServiceNamesRow />
      </Group>
      <Group title="GeoIP">
        <GeoIPRows />
      </Group>
      <Group title="Storage">
        <RetentionRow />
        <AppStoreRow />
        <FlowStoreRow />
        <BackupRow />
        <LogStoreRow />
        {/* Connections show hosts and users, so only those who may change settings see them. */}
        {canConnect && <StorageEnginesRow />}
      </Group>
      {canAdminUsers && (
        <Group title="Access">
          <UsersLinkRow />
          <SSOSettingsRow />
          <AuditLinkRow />
        </Group>
      )}
      {canSeeSystemLogs && (
        <Group title="System">
          <DiagnosticsLinkRow />
        </Group>
      )}
    </Page>
  )
}

function Group({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Section title={title}>
      <RowList>{children}</RowList>
    </Section>
  )
}

/**
 * Once the rows a user may see are drawn, the row the address points at comes into view with focus
 * on its heading. The row opens itself from the anchor. A frame later, so it has opened.
 */
function useArrival(ready: boolean) {
  const { hash, key } = useLocation()
  useEffect(() => {
    if (!ready || !hash) return
    // Held here: the frame can outlive the page it was set on (a test's teardown removes the global).
    const doc = document
    const frame = requestAnimationFrame(() => {
      const row = doc.getElementById(decodeURIComponent(hash.slice(1)))
      row?.querySelector<HTMLElement>('[data-slot="collapsible-trigger"]')?.focus({ preventScroll: true })
      row?.scrollIntoView?.({ block: "start" })
    })
    return () => cancelAnimationFrame(frame)
  }, [hash, key, ready])
}

function UsersLinkRow() {
  const users = useQuery({ queryKey: ["users"], queryFn: ({ signal }) => fetchUsers(signal) }).data?.users
  return (
    <LinkRow
      to="/settings/users"
      title="Users"
      summary={users && <SettingValue>{`${users.length} ${users.length === 1 ? "user" : "users"}`}</SettingValue>}
    />
  )
}

function AuditLinkRow() {
  const query = useQuery({ queryKey: ["audit", "last-change"], queryFn: ({ signal }) => fetchLastAuditChange(signal) })
  return (
    <LinkRow
      to="/settings/audit"
      title="Audit log"
      summary={
        query.isSuccess && (
          <SettingValue>
            {query.data ? (
              <>
                Last change <TimeAgo iso={query.data.at} now={query.dataUpdatedAt} />
              </>
            ) : (
              "Nothing recorded yet"
            )}
          </SettingValue>
        )
      }
    />
  )
}

function DiagnosticsLinkRow() {
  const state = useSystemLogLevel().data
  const level = state && levelSummary(state)
  return (
    <LinkRow
      to="/settings/diagnostics"
      title="Diagnostics"
      summary={
        level &&
        (level.temporary ? (
          <Status tone="warning" label={`Log level ${level.label}`} detail={level.detail} />
        ) : (
          <SettingValue>Log level {level.label}</SettingValue>
        ))
      }
    />
  )
}

/** Users are for admins; anyone else who opens the address lands on Settings. */
export function UsersSettings() {
  const allowed = useCan("users:admin")
  return allowed ? (
    <Page>
      <UsersCard />
    </Page>
  ) : (
    <Navigate to="/settings" replace />
  )
}

/** Flowmon's own logs are for Admins (`system:logs`); anyone else who opens the address lands on Settings. */
export function DiagnosticsSettings() {
  const allowed = useCan("system:logs")
  return allowed ? (
    <Page>
      <Diagnostics />
    </Page>
  ) : (
    <Navigate to="/settings" replace />
  )
}

export function AuditSettings() {
  const allowed = useCan("users:admin")
  return allowed ? (
    <Page>
      <AuditLogCard />
    </Page>
  ) : (
    <Navigate to="/settings" replace />
  )
}
