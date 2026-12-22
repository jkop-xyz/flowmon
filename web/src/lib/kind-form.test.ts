// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react"
import { describe, expect, it } from "vitest"

import { fixField, useKindForm, type KindField } from "@/lib/kind-form"

const fields: KindField[] = [
  { key: "url", label: "URL", type: "url", endpoint: true, required: true },
  { key: "tls", label: "TLS", type: "bool", endpoint: true, default: "false" },
  { key: "udp_port", label: "UDP port", type: "text", required: true },
  { key: "token", label: "Token", type: "secret", required: true },
]
const stored = {
  name: "Home",
  enabled: true,
  settings: { url: "https://a.example/", tls: "0", udp_port: "514" },
  secretsSet: ["token"],
}
const form = (s = stored) =>
  renderHook(() => useKindForm({ fields, stored: s, defaultName: "New", thing: "Channel", id: (k) => `f-${k}` }))

describe("a kind form", () => {
  it("keeps a stored secret while the endpoint is the same place", () => {
    const { result } = form()
    act(() => result.current.set("url", " https://a.example "))
    act(() => result.current.set("tls", "false"))
    expect(result.current.moved).toBe(false)
    let ok = false
    act(() => void (ok = result.current.validate()))
    expect(ok).toBe(true)
  })

  it("asks for the secret again once the endpoint moves", () => {
    const { result } = form()
    act(() => result.current.set("tls", "true"))
    expect(result.current.moved).toBe(true)
    act(() => void result.current.validate())
    expect(result.current.errors.token).toBe("Fill in Token.")
  })

  it("names the thing in a missing name's error", () => {
    const { result } = form()
    act(() => result.current.setName(" "))
    act(() => void result.current.validate())
    expect(result.current.errors.name).toBe("Give the Channel a name.")
  })

  it("puts a fix on the field at fault", () => {
    expect(fixField(fields, stored.settings, "port", "514")).toBe("udp_port")
    expect(fixField(fields, stored.settings, "address")).toBe("url")
    expect(fixField(fields, stored.settings, "credentials")).toBe("token")
  })
})
