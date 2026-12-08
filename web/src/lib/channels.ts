import type { Channel, ChannelInput, NotificationUser } from "@/lib/api"

/** Where a Channel sends to, for its row: the URL, or the server and topic. */
export function target(c: Channel) {
  const s = c.settings
  if (s.server && s.topic) return `${s.server.replace(/\/+$/, "")}/${s.topic}`
  return s.url ?? ""
}

export function inputOf(c: Channel, enabled = c.enabled): ChannelInput {
  return { kind: c.kind, name: c.name, enabled, settings: c.settings, secrets: {} }
}

/** Why a message to a user would go nowhere, in words that follow their name; empty when it reaches them. */
export function userNote(u: NotificationUser) {
  if (u.disabled) return "is disabled"
  return u.problem ? "has no notification settings" : ""
}
