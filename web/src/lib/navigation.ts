import type { Permission } from "@/lib/auth"
import { Activity, BookOpen, Bell, Cable, CircleHelp, Globe, History, LayoutDashboard, Monitor, ScrollText, Settings, Signpost, UserRound, type LucideIcon } from "lucide-react"

/** Each area of the app has its own colour (index.css, [data-area]). */
export type Area = "overview" | "hosts" | "remote" | "dns" | "explorer" | "logs" | "exporters" | "notifications" | "settings"

/** The sidebar's labelled groups, in order. */
export const navGroups = ["Monitor", "Manage"] as const
export type NavGroup = (typeof navGroups)[number]

export type NavItem = {
  title: string
  path: string
  group: NavGroup
  /** What a user must hold to see this item in the sidebar and to open its routes. One field, read by both. */
  permission: Permission
  area: Area
  icon: LucideIcon
  /** What the screen will show; displayed on placeholder pages until the screen exists. */
  summary: string
  /** False while the screen is a placeholder; the sidebar marks it "Soon". */
  ready: boolean
  /** Which global filters apply on this screen. */
  filters: Filters
}

export type Filters = { exporter: boolean; timeRange: boolean }

const none: Filters = { exporter: false, timeRange: false }

/** Where Setup guides leads: the MikroTik setup guide. */
export const guidesPath = "/guide/mikrotik"

export const navItems: NavItem[] = [
  {
    title: "Overview",
    group: "Monitor",
    permission: "read",
    path: "/",
    area: "overview",
    ready: true,
    filters: { exporter: true, timeRange: true },
    icon: LayoutDashboard,
    summary: "Bandwidth over time, top Local Hosts, Remote IPs, ASN Owners, countries and Service Ports.",
  },
  {
    title: "Activity",
    group: "Monitor",
    permission: "read",
    path: "/activity",
    area: "notifications",
    ready: true,
    filters: { exporter: false, timeRange: true },
    icon: History,
    summary: "Every Event Flowmon recorded, newest first, with what became of its message for each Channel.",
  },
  {
    title: "Devices",
    group: "Monitor",
    permission: "read",
    path: "/hosts",
    area: "hosts",
    ready: true,
    filters: { exporter: true, timeRange: true },
    icon: Monitor,
    summary: "Each Device's, or Local Host's, traffic over time, its Peers, DNS and the Service Ports it uses.",
  },
  {
    title: "Remote IPs",
    group: "Monitor",
    permission: "read",
    path: "/remote",
    area: "remote",
    ready: true,
    filters: { exporter: true, timeRange: true },
    icon: Globe,
    summary: "Who is on the other end: country, ASN Owner, reverse DNS and registration details.",
  },
  {
    title: "DNS",
    group: "Monitor",
    permission: "read",
    path: "/dns",
    area: "dns",
    ready: true,
    filters: { exporter: false, timeRange: true },
    icon: Signpost,
    summary: "The names looked up in DNS, blocked lookups and the DNS server's upstreams, from AdGuard Home.",
  },
  {
    title: "Flow Explorer",
    group: "Monitor",
    permission: "read",
    path: "/flows",
    area: "explorer",
    ready: true,
    filters: { exporter: true, timeRange: true },
    icon: Activity,
    summary: "A filterable, sortable table of raw Flows with every decoded field.",
  },
  {
    title: "Logs",
    group: "Monitor",
    permission: "logs:read",
    path: "/logs",
    area: "logs",
    ready: true,
    filters: { exporter: false, timeRange: true },
    icon: ScrollText,
    summary: "Log lines from your servers and apps: filter, search, follow live and group.",
  },
  {
    title: "Sources",
    group: "Manage",
    permission: "read",
    path: "/sources",
    area: "exporters",
    ready: true,
    filters: { exporter: true, timeRange: false },
    icon: Cable,
    summary: "Is everything still sending? Each Exporter and every Data Source, with its health.",
  },
  {
    title: "Notifications",
    group: "Manage",
    permission: "read",
    path: "/notifications",
    area: "notifications",
    ready: true,
    filters: none,
    icon: Bell,
    summary: "What Flowmon recorded, the Rules that watch for it, scheduled Reports and where messages go.",
  },
  {
    title: "Settings",
    group: "Manage",
    permission: "read",
    path: "/settings",
    area: "settings",
    ready: true,
    filters: none,
    icon: Settings,
    summary: "Local Networks, the Public URL, retention, databases, GeoIP and Diagnostics.",
  },
  {
    title: "Setup guides",
    group: "Manage",
    permission: "read",
    path: guidesPath,
    area: "exporters",
    ready: true,
    filters: none,
    icon: BookOpen,
    summary: "How to set up a MikroTik router to send Flows and answer SNMP.",
  },
]

/** The items a user holding these permissions sees in the sidebar, in order. */
export function visibleNavItems(permissions: readonly Permission[], items: readonly NavItem[] = navItems): NavItem[] {
  return items.filter((i) => permissions.includes(i.permission))
}

/** Pages inside an item's area that ask for more than the item does: the Settings pages for Admins. */
const gatedPages: Record<string, PageAccess> = {
  "/settings/users": { title: "Users", permission: "users:admin" },
  "/settings/audit": { title: "the Audit log", permission: "users:admin" },
  "/settings/diagnostics": { title: "Diagnostics", permission: "system:logs" },
}

/** What a page is called in "You don't have access to …", and what opening it takes. */
export type PageAccess = { title: string; permission: Permission }

/**
 * What it takes to open a path: its own page's permission, else that of the sidebar item it
 * belongs to. Undefined for a path outside every item, which stays open (the not-found page).
 */
export function pageAccess(path: string, items: readonly NavItem[] = navItems): PageAccess | undefined {
  const pathname = routePath(path)
  if (Object.hasOwn(gatedPages, pathname)) return gatedPages[pathname]
  const activePath = routeMeta(pathname).activePath
  return items.find((i) => i.path === activePath || i.path === pathname)
}

/** Whether these permissions open a path. */
export function canOpenPath(pathname: string, permissions: readonly Permission[], items: readonly NavItem[] = navItems): boolean {
  const access = pageAccess(pathname, items)
  return !access || permissions.includes(access.permission)
}

export type RouteMeta = {
  title: string
  area: Area
  icon: LucideIcon
  /** The sidebar item to highlight. */
  activePath: string
  filters: Filters
  /** For a page inside a sidebar item's area, such as a Device: that item, to go back to. */
  parent?: { path: string; title: string }
}

/** A path as the router matches it, which ignores case and trailing slashes: "/Settings/Users/" is "/settings/users". */
export function routePath(pathname: string): string {
  return pathname.replace(/\/+$/, "").toLowerCase() || "/"
}

/** Title, active sidebar item and filters for any path, including ones not in the sidebar. */
export function routeMeta(path: string): RouteMeta {
  const pathname = routePath(path)
  // The guide is the Setup guides item's page, under its own name.
  if (pathname === guidesPath) return { ...within(guidesPath), title: "MikroTik setup guide", filters: none }
  const item = navItems.find((i) => i.path === pathname)
  if (item) return { ...within(item.path), filters: item.ready ? item.filters : none }
  // Diagnostics reads Flowmon's own log lines, so the time range applies.
  if (pathname === "/settings/diagnostics") return { ...within("/settings", settingsPages.diagnostics), filters: { exporter: false, timeRange: true } }
  if (pathname.startsWith("/notifications/")) return { ...within("/notifications"), filters: none }
  if (pathname.startsWith("/settings/")) return { ...within("/settings", settingsPageTitle(pathname)), filters: none }
  if (pathname.startsWith("/hosts/")) return { ...within("/hosts", "Local Host"), filters: { exporter: true, timeRange: true } }
  if (pathname.startsWith("/devices/")) return { ...within("/hosts", "Device"), filters: { exporter: true, timeRange: true } }
  if (pathname.startsWith("/remote/")) return { ...within("/remote", "Remote IP"), filters: { exporter: true, timeRange: true } }
  if (pathname.startsWith("/sources/exporters/")) return { ...within("/sources", "Exporter"), filters: none }
  if (pathname.startsWith("/snmp/")) return { ...within("/sources", "SNMP device"), filters: { exporter: false, timeRange: true } }
  if (pathname.startsWith("/dns/")) return { ...within("/dns", "Domain"), filters: { exporter: false, timeRange: true } }
  if (pathname === "/profile") return { title: "Profile", area: "settings", icon: UserRound, activePath: "", filters: none }
  if (pathname === "/guide/classification") return { ...within("/sources", "Classification guide"), filters: none }
  return { title: "Page not found", area: "overview", icon: CircleHelp, activePath: "", filters: none }
}

/** The pages below Settings (/settings/<key>), by the name the page and the tab title use. The rest of Settings is rows on its page. */
export const settingsPages: Record<string, string> = {
  users: "Users",
  audit: "Audit log",
  diagnostics: "Diagnostics",
}

function settingsPageTitle(pathname: string): string | undefined {
  const page = pathname.slice("/settings/".length)
  return Object.hasOwn(settingsPages, page) ? settingsPages[page] : undefined
}

/** The tabs of Notifications (/notifications/<key>). */
export const notificationTabs = { rules: "Rules", reports: "Reports", channels: "Channels" } as const

/**
 * The browser tab's title for a path: "<Page> · Flowmon", with the page's parent between for one
 * inside another ("printer-1 · Devices · Flowmon"). `subject` is what a detail page is about, once
 * it knows ("printer-1"); until then the page's own name stands in.
 */
export function documentTitle(pathname: string, subject?: string): string {
  const meta = routeMeta(pathname)
  const [, area, page = ""] = routePath(pathname).split("/")
  const within = (names: Record<string, string>, parent: string) => (names[page] ? [names[page], parent] : [parent])
  const parts =
    area === "settings" ? within(settingsPages, "Settings")
    : area === "notifications" ? within(notificationTabs, "Notifications")
    : area === "sources" && page === "exporters" ? [subject || meta.title, "Exporters"]
    : meta.parent ? [subject || meta.title, meta.parent.title]
    : [meta.title]
  return [...parts, "Flowmon"].join(" · ")
}

/**
 * A page inside a sidebar item's area: its colour, icon and highlight. With a title of
 * its own, it is a page below the item, such as a Device, and goes back to it.
 */
function within(path: string, title?: string) {
  const item = navItems.find((i) => i.path === path)!
  const meta = { title: title ?? item.title, area: item.area, icon: item.icon, activePath: item.path }
  return title ? { ...meta, parent: { path: item.path, title: item.title } } : meta
}
