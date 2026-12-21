import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

/** The text of the `{ … }` that holds the character at `at`. */
function enclosingObject(text: string, at: number) {
  let start = at
  for (let depth = 0; start > 0; start--) {
    const c = text[start - 1]
    if (c === "}") depth++
    else if (c === "{" && depth-- === 0) break
  }
  let end = at
  for (let depth = 0; end < text.length; end++) {
    const c = text[end]
    if (c === "{") depth++
    else if (c === "}" && depth-- === 0) break
  }
  return text.slice(start, end)
}

/**
 * One polling rule: a window in the past is settled, so the data of a range must not be polled for one.
 * A query whose key holds the range (`range.value`) sets its `refetchInterval` with `pollEvery(range, ms)`,
 * which is `false` for such a window, and never with a plain number.
 */
describe("polling rule", () => {
  it("polls the data of a range with pollEvery", () => {
    const wrong = files.flatMap((f) =>
      [...f.text.matchAll(/\brefetchInterval:/g)]
        .map((m) => ({ options: enclosingObject(f.text, m.index), at: m.index }))
        .filter(({ options }) => /queryKey:[^\n]*\brange\.value\b/.test(options))
        .filter(({ options }) => !/\brefetchInterval: pollEvery\(range, /.test(options))
        .map(({ at }) => `${f.name}:${f.text.slice(0, at).split("\n").length}`),
    )
    expect(wrong).toEqual([])
  })

  it("keeps no timer of its own on the range", () => {
    const wrong = files
      .filter((f) => /\bsetInterval\(/.test(f.text) && /\brange\.value\b/.test(f.text))
      .map((f) => f.name)
    expect(wrong).toEqual([])
  })
})
