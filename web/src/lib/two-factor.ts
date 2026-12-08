import { deleteJSON, getJSON, postJSON, putJSON } from "@/lib/api"

/** A user's own two-factor state, for the Profile. */
export type TwoFactorStatus = {
  enabled: boolean
  recoveryCodesLeft: number
  /** An admin's policy covers this user, so they can't turn it off. */
  required: boolean
  /** False when Flowmon has no key to seal secrets with. */
  available: boolean
  /** Accounts without a password sign in through their provider and have nothing to protect. */
  password: boolean
}

export const fetchTwoFactor = (signal?: AbortSignal) => getJSON<TwoFactorStatus>("/api/me/2fa", signal)

/** The secret to type in and the otpauth:// address behind the QR code. */
export type TwoFactorSetup = { secret: string; uri: string }

export const beginTwoFactor = () => postJSON<TwoFactorSetup>("/api/me/2fa/setup", {})

export const enableTwoFactor = (code: string) => postJSON<{ recoveryCodes: string[] }>("/api/me/2fa/enable", { code })

export const disableTwoFactor = (password: string, code: string) =>
  postJSON<{ ok: boolean }>("/api/me/2fa/disable", { password, code })

export const newRecoveryCodes = (code: string) =>
  postJSON<{ recoveryCodes: string[] }>("/api/me/2fa/recovery-codes", { code })

/** An admin turning off a user's two-factor sign-in: they lost their phone and codes. */
export const resetTwoFactor = (userId: string) => deleteJSON<{ ok: boolean }>(`/api/users/${encodeURIComponent(userId)}/2fa`)

export type TwoFactorRequirement = "off" | "admins" | "all"

export const requirements: { value: TwoFactorRequirement; label: string }[] = [
  { value: "off", label: "Nobody" },
  { value: "admins", label: "Admins" },
  { value: "all", label: "Everyone with a password" },
]

export type TwoFactorPolicy = { require: TwoFactorRequirement; available: boolean }

export const fetchTwoFactorPolicy = (signal?: AbortSignal) => getJSON<TwoFactorPolicy>("/api/settings/two-factor", signal)

export const saveTwoFactorPolicy = (require: TwoFactorRequirement) =>
  putJSON<TwoFactorPolicy>("/api/settings/two-factor", { require })

/** The second step of signing in: the challenge from the password step, and a code from the app or a recovery code. */
export const completeLogin = (challenge: string, code: string) =>
  postJSON<{ user: unknown }>("/api/auth/login/2fa", { challenge, code })

/** A secret in groups of four, easier to read and type. */
export const groupSecret = (secret: string) => secret.replace(/(.{4})/g, "$1 ").trim()
