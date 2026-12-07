import { deleteJSON, getJSON, postJSON, putJSON } from "@/lib/api"

/** What the login page offers besides the password. */
export type SignInMethods = { password: boolean; sso: { enabled: boolean; label?: string } }

export const fetchSignInMethods = (signal?: AbortSignal) => getJSON<SignInMethods>("/api/auth/methods", signal)

/** Starting single sign-on is a full page visit: the browser goes to the provider and comes back signed in. */
export const ssoStartPath = "/api/auth/oidc/start"

export type SSOSettings = {
  issuer: string
  clientId: string
  /** The secret itself is never sent. */
  clientSecretSet: boolean
  scopes: string[]
  groupsClaim: string
  adminGroup: string
  operatorGroup: string
  viewerGroup: string
  createUsers: boolean
  buttonLabel: string
  /** What to register at the provider; empty until the Public URL is set. */
  redirectUrl: string
  locked: boolean
  env: string
}

export type SSOUpdate = Partial<Omit<SSOSettings, "clientSecretSet" | "redirectUrl" | "locked" | "env">> & {
  /** Empty keeps the stored secret. */
  clientSecret?: string
}

export const fetchSSOSettings = (signal?: AbortSignal) => getJSON<SSOSettings>("/api/settings/sso", signal)

export const saveSSOSettings = (update: SSOUpdate) => putJSON<SSOSettings>("/api/settings/sso", update)

/** The signed-in user's own link to the provider. */
export type MySSO = { enabled: boolean; label?: string; linked?: boolean; hasPassword?: boolean }

export const fetchMySSO = (signal?: AbortSignal) => getJSON<MySSO>("/api/me/sso", signal)

export const startLink = () => postJSON<{ url: string }>("/api/me/sso/link", {})

export const unlinkSSO = () => deleteJSON<{ ok: boolean }>("/api/me/sso")

const signInLabels: Record<string, string> = { password: "Password", sso: "SSO", "password+sso": "Password and SSO" }

/** How an account signs in, for the Users page. */
export const signInLabel = (signIn: string) => signInLabels[signIn] ?? signIn
