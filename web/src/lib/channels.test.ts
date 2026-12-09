import { describe, expect, it } from "vitest"

import type { Channel, NotificationUser } from "@/lib/api"
import { target, userNote } from "@/lib/channels"

const user = (u: Partial<NotificationUser>): NotificationUser => ({ id: "u1", username: "alice", disabled: false, readsLogs: true, ...u })

describe("userNote", () => {
  it("says nothing for a user who can be reached", () => {
    expect(userNote(user({}))).toBe("")
  })
  it("says why a user gets nothing", () => {
    expect(userNote(user({ problem: "the user has no notification settings" }))).toBe("has no notification settings")
    expect(userNote(user({ disabled: true, problem: "the user is disabled" }))).toBe("is disabled")
  })
})

describe("target", () => {
  const channel = (settings: Record<string, string>) => ({ settings }) as Channel
  it("joins an ntfy server and topic without doubling the slash", () => {
    expect(target(channel({ server: "http://192.0.2.5:8080/", topic: "alerts" }))).toBe("http://192.0.2.5:8080/alerts")
  })
  it("shows a webhook's URL", () => {
    expect(target(channel({ url: "http://192.0.2.5/hook" }))).toBe("http://192.0.2.5/hook")
  })
})
