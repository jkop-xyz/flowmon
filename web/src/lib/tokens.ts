import { deleteJSON, getJSON, postJSON } from "@/lib/api"
import type { Permission } from "@/lib/auth"

/** A personal API token as listed. The token itself is shown once, when it is created. */
export type ApiToken = {
  id: string
  name: string
  /** The token's first characters, to tell tokens apart. */
  prefix: string
  permissions: Permission[]
  createdAt: string
  expiresAt: string | null
  lastUsedAt: string | null
  lastUsedIp: string
}

export type TokenExpiry = "30d" | "90d" | "365d" | "never"

export const expiries: { value: TokenExpiry; label: string }[] = [
  { value: "30d", label: "30 days" },
  { value: "90d", label: "90 days" },
  { value: "365d", label: "1 year" },
  { value: "never", label: "Never" },
]

export const permissionLabels: Record<Permission, string> = {
  read: "Read everything",
  "preferences:write": "Change your own preferences",
  "labels:write": "Name devices, hosts and services",
  "notifications:mute": "Mute notifications",
  "rules:write": "Edit notification rules",
  "channels:write": "Manage notification channels",
  "exporters:write": "Manage Exporters",
  "sources:write": "Manage data sources",
  "logs:read": "Read logs",
  "system:logs": "Read Flowmon's own logs",
  "settings:write": "Change settings",
  backup: "Download backups",
  "users:admin": "Manage users and their tokens",
}

/** Two presets for the permission checkboxes, limited to what the user holds. */
export const presets: { label: string; pick: (own: Permission[]) => Permission[] }[] = [
  { label: "Read only", pick: (own) => own.filter((p) => p === "read") },
  { label: "Same as my role", pick: (own) => [...own] },
]

/** A token's permissions in a few words. */
export function permissionSummary(perms: Permission[]): string {
  if (perms.length === 1 && perms[0] === "read") return "Read only"
  return perms.map((p) => permissionLabels[p] ?? p).join(", ")
}

export const isExpired = (t: ApiToken, now: number) => t.expiresAt !== null && new Date(t.expiresAt).getTime() <= now

export const fetchTokens = (signal?: AbortSignal) => getJSON<{ tokens: ApiToken[] }>("/api/me/tokens", signal)

export const createToken = (t: { name: string; expiry: TokenExpiry; permissions: Permission[] }) =>
  postJSON<{ token: ApiToken; secret: string }>("/api/me/tokens", t)

export const revokeToken = (id: string) => deleteJSON<{ ok: boolean }>(`/api/me/tokens/${encodeURIComponent(id)}`)

export const fetchUserTokens = (userId: string, signal?: AbortSignal) =>
  getJSON<{ tokens: ApiToken[] }>(`/api/users/${encodeURIComponent(userId)}/tokens`, signal)

export const revokeUserToken = (userId: string, tokenId: string) =>
  deleteJSON<{ ok: boolean }>(`/api/users/${encodeURIComponent(userId)}/tokens/${encodeURIComponent(tokenId)}`)
