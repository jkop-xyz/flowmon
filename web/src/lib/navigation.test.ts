import { describe, expect, it } from "vitest"

import type { Permission } from "@/lib/auth"
import { canOpenPath, navGroups, navItems, routeMeta, routePath, visibleNavItems, type NavItem } from "@/lib/navigation"

/** What each role holds, as internal/auth/permission.go grants it. */
const rolePermissions: Record<"viewer" | "operator" | "admin", Permission[]> = {
  viewer: ["read", "preferences:write"],
  operator: ["read", "preferences:write", "labels:write", "notifications:mute", "rules:write", "logs:read"],
  admin: ["read", "preferences:write", "labels:write", "notifications:mute", "rules:write", "logs:read", "system:logs", "channels:write", "exporters:write", "sources:write", "settings:write", "backup", "users:admin"],
}

/** A path inside each item's area, as well as the item's own. */
const insideArea: Record<string, string> = {
  "/hosts": "/hosts/192.168.88.10",
  "/remote": "/remote/192.0.2.1",
  "/sources": "/snmp/router-1",
  "/notifications": "/notifications/rules",
  "/settings": "/settings/retention",
}

const pathsOf = (item: NavItem) => [item.path, ...(insideArea[item.path] ? [insideArea[item.path]] : [])]

describe("navigation permissions", () => {
  it("shows a Viewer only entries whose routes let them in", () => {
    const visible = visibleNavItems(rolePermissions.viewer)
    expect(visible.length).toBeGreaterThan(0)
    for (const item of visible) for (const path of pathsOf(item)) expect(canOpenPath(path, rolePermissions.viewer)).toBe(true)
  })

  it("lets no one reach an entry the sidebar hides", () => {
    const gated: NavItem[] = [...navItems, { ...navItems[0], title: "Gated", path: "/gated", permission: "settings:write" }]
    for (const perms of [[], rolePermissions.viewer, rolePermissions.operator, rolePermissions.admin]) {
      const visible = new Set(visibleNavItems(perms, gated))
      for (const item of gated) {
        const shown = visible.has(item)
        for (const path of pathsOf(item)) expect(canOpenPath(path, perms, gated), `${item.title} ${path}`).toBe(shown)
      }
    }
  })

  it("hides a gated entry from a Viewer and shows it to an Admin", () => {
    const logs: NavItem = { ...navItems[0], title: "Logs", path: "/logs", permission: "settings:write" }
    expect(visibleNavItems(rolePermissions.viewer, [logs])).toEqual([])
    expect(visibleNavItems(rolePermissions.admin, [logs])).toEqual([logs])
  })

  it("shows Logs to an Operator and an Admin, never to a Viewer, and keeps the Viewer off the page", () => {
    const titles = (perms: Permission[]) => visibleNavItems(perms).map((i) => i.title)
    expect(titles(rolePermissions.viewer)).not.toContain("Logs")
    expect(titles(rolePermissions.operator)).toContain("Logs")
    expect(titles(rolePermissions.admin)).toContain("Logs")
    expect(canOpenPath("/logs", rolePermissions.viewer)).toBe(false)
    expect(canOpenPath("/logs", rolePermissions.operator)).toBe(true)
  })

  it("has no System logs item: Diagnostics is a Settings page, and its title and filters are Settings'", () => {
    const titles = (perms: Permission[]) => visibleNavItems(perms).map((i) => i.title)
    for (const perms of [rolePermissions.viewer, rolePermissions.operator, rolePermissions.admin]) expect(titles(perms)).not.toContain("System logs")
    expect(routeMeta("/settings/diagnostics")).toMatchObject({ title: "Diagnostics", activePath: "/settings", parent: { path: "/settings" }, filters: { timeRange: true } })
  })

  it("keeps the Admins' Settings pages to Admins, whom the Settings item alone doesn't make", () => {
    for (const path of ["/settings/users", "/settings/audit", "/settings/diagnostics"]) {
      expect(canOpenPath(path, rolePermissions.viewer), path).toBe(false)
      expect(canOpenPath(path, rolePermissions.operator), path).toBe(false)
      expect(canOpenPath(path, rolePermissions.admin), path).toBe(true)
    }
    expect(canOpenPath("/settings", rolePermissions.viewer)).toBe(true)
  })

  it.each(["/settings/users/", "/Settings/Users", "/SETTINGS/AUDIT//", "/settings/diagnostics/", "/LOGS", "/logs/"])(
    "gates %s as the router opens it, ignoring case and trailing slashes, and highlights the same sidebar item",
    (path) => {
      expect(canOpenPath(path, rolePermissions.viewer)).toBe(false)
      expect(routeMeta(path).activePath).toBe(routeMeta(routePath(path)).activePath)
      expect(routeMeta(path).activePath).not.toBe("")
    },
  )

  it("keeps the root as /", () => {
    expect(routePath("/")).toBe("/")
    expect(routePath("//")).toBe("/")
    expect(routeMeta("/").activePath).toBe("/")
  })

  it("keeps the order of the groups: Activity after Overview, Setup guides last in Manage", () => {
    const titles = (group: string) => visibleNavItems(rolePermissions.admin).filter((i) => i.group === group).map((i) => i.title)
    expect(titles("Monitor")).toEqual(["Overview", "Activity", "Devices", "Remote IPs", "DNS", "Flow Explorer", "Logs"])
    expect(titles("Manage")).toEqual(["Sources", "Notifications", "Settings", "Setup guides"])
  })

  it("opens Activity for everyone who reads, with the time range and no Exporter filter", () => {
    expect(canOpenPath("/activity", rolePermissions.viewer)).toBe(true)
    expect(routeMeta("/activity")).toMatchObject({ title: "Activity", activePath: "/activity", filters: { exporter: false, timeRange: true } })
  })

  it("highlights Setup guides on the MikroTik guide, under the guide's own name", () => {
    expect(routeMeta("/guide/mikrotik")).toMatchObject({ title: "MikroTik setup guide", activePath: "/guide/mikrotik" })
    expect(routeMeta("/guide/mikrotik").parent).toBeUndefined()
  })

  it("puts every entry in a labelled group", () => {
    for (const item of navItems) expect(navGroups).toContain(item.group)
  })
})
