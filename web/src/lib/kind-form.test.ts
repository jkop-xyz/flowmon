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

  it("shows what is stored now, except where the person changed it", () => {
    const { result, rerender } = renderHook(
      (s: typeof stored) => useKindForm({ fields, stored: s, defaultName: "New", thing: "Channel", id: (k) => k }),
      { initialProps: stored },
    )
    const clean = JSON.stringify(result.current.draft)
    act(() => result.current.setName("Home 2"))
    act(() => result.current.set("udp_port", "5514"))
    // Typed and taken back is no change.
    act(() => result.current.set("url", "https://b.example"))
    act(() => result.current.set("url", stored.settings.url))
    rerender({ ...stored, name: "Renamed", enabled: false, settings: { ...stored.settings, url: "https://c.example", udp_port: "1514" } })
    expect(result.current.name).toBe("Home 2")
    expect(result.current.enabled).toBe(false)
    expect(result.current.values).toEqual({ url: "https://c.example", tls: "0", udp_port: "5514", token: "" })
    expect(result.current.moved).toBe(false)
    // With nothing changed by the person, a change elsewhere is no draft to discard.
    act(() => result.current.setName("Renamed"))
    act(() => result.current.set("udp_port", "1514"))
    expect(JSON.stringify(result.current.draft)).toBe(clean)
  })

  it("turns a switch the way it was clicked, also back to how it was before a poll changed it", () => {
    const { result, rerender } = renderHook(
      (s: typeof stored) => useKindForm({ fields, stored: s, defaultName: "New", thing: "Channel", id: (k) => k }),
      { initialProps: stored },
    )
    act(() => result.current.setEnabled(false))
    rerender({ ...stored, enabled: false })
    act(() => result.current.setEnabled(true))
    expect(result.current.enabled).toBe(true)
  })

  it("keeps what a link filled in for a new one after the link leaves the address", () => {
    const { result, rerender } = renderHook(
      (fill: Record<string, string>) => useKindForm({ fields, fill, defaultName: "New", thing: "Data Source", id: (k) => k }),
      { initialProps: { url: "https://a.example" } as Record<string, string> },
    )
    rerender({})
    expect(result.current.values.url).toBe("https://a.example")
  })

  it("puts a fix on the field at fault", () => {
    expect(fixField(fields, stored.settings, "port", "514")).toBe("udp_port")
    expect(fixField(fields, stored.settings, "address")).toBe("url")
    expect(fixField(fields, stored.settings, "credentials")).toBe("token")
  })
})
