import { ApiError, postJSON } from "@/lib/api"

export type Role = "admin" | "operator" | "viewer"

/** What the API lets a user do. The API enforces it; the UI only avoids dead buttons. */
export type Permission =
  | "read"
  | "preferences:write"
  | "labels:write"
  | "notifications:mute"
  | "rules:write"
  | "channels:write"
  | "exporters:write"
  | "sources:write"
  | "logs:read"
  | "system:logs"
  | "settings:write"
  | "backup"
  | "users:admin"

export type User = {
  username: string
  role: Role
  permissions: Permission[]
  /** Signed in with a one-time password: nothing else works until it is changed. */
  mustChangePassword: boolean
  /** An admin requires two-factor sign-in and this user hasn't set it up: nothing else works until they do. */
  mustSetUpTwoFactor: boolean
}

export type SetupStep = "database" | "admin" | "done"

export type SetupStatus = {
  step: SetupStep
  databaseLocked: boolean
  database?: string
  databaseUnavailable: boolean
  sslModes: string[]
}

export type DatabaseChoice =
  | { driver: "sqlite" }
  | {
      driver: "postgres"
      host: string
      port: number
      database: string
      user: string
      password: string
      schema: string
      sslMode: string
    }

export async function fetchSetupStatus(signal?: AbortSignal): Promise<SetupStatus> {
  const response = await fetch("/api/setup/status", { signal })
  if (!response.ok) throw new ApiError(response.status, "the App Store isn't available")
  return (await response.json()) as SetupStatus
}

/** The current user, or null when not logged in. */
export async function fetchSession(signal?: AbortSignal): Promise<User | null> {
  const response = await fetch("/api/auth/session", { signal })
  if (response.status === 401) return null
  if (!response.ok) throw new ApiError(response.status, "the App Store isn't available")
  return ((await response.json()) as { user: User }).user
}

/** A right password either signs in, or, with two-factor sign-in, answers with a challenge the code step completes. */
export type LoginResult = { user?: User; twoFactor?: { challenge: string; expiresIn: number } }

export const login = (username: string, password: string) =>
  postJSON<LoginResult>("/api/auth/login", { username, password })

/** `redirect` is the identity provider's sign-out page, for a session that began with single sign-on. */
export const logout = () => postJSON<{ ok: boolean; redirect?: string }>("/api/auth/logout", {})

export const testDatabase = (token: string, database: DatabaseChoice) =>
  postJSON<{ ok: boolean }>("/api/setup/database/test", { token, database })

export const configureDatabase = (token: string, database: DatabaseChoice) =>
  postJSON<{ ok: boolean }>("/api/setup/database", { token, database })

export const createAdmin = (token: string, username: string, password: string) =>
  postJSON<{ ok: boolean }>("/api/setup/admin", { token, username, password })
