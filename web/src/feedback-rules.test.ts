import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

/**
 * One feedback rule: Flowmon never asks through the browser. A destructive action asks with
 * useConfirm, and a form says what is wrong under the field (see lib/field-errors.ts), so the
 * browser's own dialog and validation bubbles never show.
 */
describe("feedback rule", () => {
  it("asks with useConfirm, never the browser's confirm()", () => {
    const browserConfirm = /\bwindow\.confirm\(|(?:\bif|&&|\|\||!)\s*\(?\s*confirm\(/
    expect(files.filter((f) => browserConfirm.test(f.text)).map((f) => f.name)).toEqual([])
  })

  it("puts noValidate on every form, so errors are Flowmon's words under the field", () => {
    const wrong = files.flatMap((f) =>
      [...f.text.matchAll(/<form\b/g)]
        .filter((m) => !/noValidate/.test(f.text.slice(m.index, m.index + 400).split(/\n\s*>/)[0]))
        .map(() => f.name),
    )
    expect(wrong).toEqual([])
  })

  it("leaves a missing value to the form's own check, not the required attribute", () => {
    const requiredAttribute = /^\s+required(?:=\{[^}]*\})?\s*\/?>?\s*$/m
    expect(files.filter((f) => requiredAttribute.test(f.text)).map((f) => f.name)).toEqual([])
  })
})
