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

/** What single sign-on failures say, by the code the server sends back. internal/sso/flow.go keeps the same sentences. */
const ssoErrorMessages: Record<string, string> = {
  not_configured: "Single sign-on isn't set up.",
  no_public_url: "Single sign-on needs the Public URL to be set in Settings.",
  provider_unreachable: "Couldn't reach the identity provider. Try again in a moment.",
  provider_refused: "The identity provider didn't sign you in.",
  failed: "The sign-in didn't work. Try again.",
  not_added: "Ask an admin to add you.",
  no_group: "Your account isn't in a group that may use Flowmon.",
  disabled: "This account is disabled.",
  last_admin: "Signing you in would demote the last admin. Ask another admin to change the groups first.",
  store_unavailable: "Flowmon can't check accounts right now because the App Store isn't answering.",
  already_taken: "That single sign-on account is already linked to another user.",
  already_linked: "Your account is already linked to a single sign-on account. Unlink it first.",
  sign_in_first: "Sign in to Flowmon first, then link your account from your profile.",
}

/** The sentence for the sso_error code in a page's address, or null without one. Only fixed sentences are shown, never text from the address. */
export function ssoErrorMessage(code: string | null): string | null {
  if (!code) return null
  return Object.hasOwn(ssoErrorMessages, code) ? ssoErrorMessages[code] : ssoErrorMessages.failed
}
