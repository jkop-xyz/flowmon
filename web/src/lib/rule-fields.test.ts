import { describe, expect, it } from "vitest"

import type { RuleField } from "@/lib/api"
import { cooldownLabel, fieldShown, overrideOf } from "@/lib/rule-fields"

const subject: RuleField = { key: "subject", label: "Who", type: "select", default: "any_device" }
const device: RuleField = { key: "device", label: "Device", type: "device", when: "subject=device" }
const host: RuleField = { key: "host", label: "Local Host", type: "text", when: "subject=host,network" }
const fields = [subject, device, host]

describe("fieldShown", () => {
  it("shows a field with no condition", () => {
    expect(fieldShown(subject, fields, {})).toBe(true)
  })

  it("follows the other field's value, falling back to its default", () => {
    expect(fieldShown(device, fields, {})).toBe(false)
    expect(fieldShown(device, fields, { subject: "device" })).toBe(true)
    expect(fieldShown(device, fields, { subject: "host" })).toBe(false)
  })

  it("accepts any of several values", () => {
    expect(fieldShown(host, fields, { subject: "network" })).toBe(true)
    expect(fieldShown(host, fields, { subject: "device" })).toBe(false)
  })
})

describe("cooldownLabel", () => {
  it("names the choices and falls back to minutes", () => {
    expect(cooldownLabel(3600)).toBe("1 hour")
    expect(cooldownLabel(5400)).toBe("90 minutes")
  })
})

describe("overrideOf", () => {
  const builtin = { title: "New Device: {{.Device.Label}}", body: "{{.Device.Label}} appeared." }
  it("stores nothing for text equal to the built-in one", () => {
    expect(overrideOf(builtin, { ...builtin, body: ` ${builtin.body}\n` })).toEqual({ title: "", body: "" })
  })
  it("stores only the part that was changed", () => {
    expect(overrideOf(builtin, { title: "Hi {{.Device.Label}}", body: builtin.body })).toEqual({ title: "Hi {{.Device.Label}}", body: "" })
  })
})
