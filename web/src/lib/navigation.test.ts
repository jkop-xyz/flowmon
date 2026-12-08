import { describe, expect, it } from "vitest"

import type { Permission } from "@/lib/auth"
import { canOpenPath, navGroups, navItems, visibleNavItems, type NavItem } from "@/lib/navigation"

/** What each role holds, as internal/auth/permission.go grants it. */
const rolePermissions: Record<"viewer" | "operator" | "admin", Permission[]> = {
  viewer: ["read", "preferences:write"],
  operator: ["read", "preferences:write", "labels:write", "notifications:mute", "rules:write"],
  admin: ["read", "preferences:write", "labels:write", "notifications:mute", "rules:write", "channels:write", "exporters:write", "sources:write", "settings:write", "backup", "users:admin"],
}

/** A path inside each item's area, as well as the item's own. */
const insideArea: Record<string, string> = {
  "/hosts": "/hosts/192.168.88.10",
  "/remote": "/remote/192.0.2.1",
  "/sources": "/snmp/router-1",
  "/notifications": "/notifications/rules",
  "/settings": "/settings/stores",
}

const pathsOf = (item: NavItem) => [item.path, ...(insideArea[item.path] ? [insideArea[item.path]] : [])]

describe("navigation permissions", () => {
  it("shows a Viewer only entries whose routes let them in", () => {
    const visible = visibleNavItems(rolePermissions.viewer)
    expect(visible.length).toBeGreaterThan(0)
    for (const item of visible) for (const path of pathsOf(item)) expect(canOpenPath(path, rolePermissions.viewer)).toBe(true)
  })

  it("lets no one reach an entry the sidebar hides", () => {
    const gated: NavItem[] = [...navItems, { ...navItems[0], title: "Logs", path: "/logs", permission: "settings:write" }]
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

  it("puts every entry in a labelled group", () => {
    for (const item of navItems) expect(navGroups).toContain(item.group)
  })
})
