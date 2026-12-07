import { deleteJSON, getJSON, postJSON, putJSON } from "@/lib/api"
import type { Permission, Role, User } from "@/lib/auth"

export const roles: { value: Role; label: string; detail: string }[] = [
  { value: "admin", label: "Admin", detail: "Everything, including users and backups." },
  { value: "operator", label: "Operator", detail: "Labels, rules and muting notifications; no settings." },
  { value: "viewer", label: "Viewer", detail: "Read-only, plus their own preferences." },
]

export const roleLabel = (role: string) => roles.find((r) => r.value === role)?.label ?? role

export type Account = {
  id: string
  username: string
  role: Role
  /** How they sign in: "password", "sso" or "password+sso". */
  signIn: string
  email?: string
  disabled: boolean
  mustChangePassword: boolean
  lastLoginAt: string | null
  createdAt: string
  /** How many unexpired API tokens they have. */
  tokenCount: number
  /** They have turned on two-factor sign-in. */
  twoFactor: boolean
}

export const fetchUsers = (signal?: AbortSignal) => getJSON<{ users: Account[] }>("/api/users", signal)

export const addUser = (u: { username: string; role: Role; password: string }) =>
  postJSON<{ user: Account }>("/api/users", u)

export const updateUser = (id: string, change: { role?: Role; disabled?: boolean }) =>
  putJSON<{ user: Account }>(`/api/users/${encodeURIComponent(id)}`, change)

export const resetPassword = (id: string, password: string) =>
  postJSON<{ ok: boolean }>(`/api/users/${encodeURIComponent(id)}/password`, { password })

export const deleteUser = (id: string) => deleteJSON<{ ok: boolean }>(`/api/users/${encodeURIComponent(id)}`)

export type Profile = {
  username: string
  role: Role
  permissions: Permission[]
  email: string
  lastLoginAt: string | null
  createdAt: string
}

export const fetchProfile = (signal?: AbortSignal) => getJSON<{ profile: Profile }>("/api/me", signal)

export const saveEmail = (email: string) => putJSON<{ profile: Profile }>("/api/me", { email })

export const changePassword = (currentPassword: string, newPassword: string) =>
  postJSON<{ user: User }>("/api/me/password", { currentPassword, newPassword })

export type SessionInfo = {
  id: string
  browser: string
  clientIp: string
  createdAt: string
  lastSeenAt: string
  current: boolean
}

export const fetchSessions = (signal?: AbortSignal) => getJSON<{ sessions: SessionInfo[] }>("/api/me/sessions", signal)

export const endSession = (id: string) => deleteJSON<{ ok: boolean }>(`/api/me/sessions/${encodeURIComponent(id)}`)

export const endOtherSessions = () => deleteJSON<{ ok: boolean }>("/api/me/sessions")

const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

/** A random one-time password without look-alike characters, to read out or paste. */
export function generatePassword(length = 16): string {
  const bytes = crypto.getRandomValues(new Uint8Array(length))
  return Array.from(bytes, (b) => alphabet[b % alphabet.length]).join("")
}
