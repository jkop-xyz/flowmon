import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))
const queries = files.find((f) => f.name === "lib/queries.ts")!
const others = files.filter((f) => f !== queries)

/** The text of queries.ts that builds a range's query: the only place that reads `range.value`. */
const helpers = queries.text.slice(queries.text.indexOf("const pollOf"), queries.text.indexOf("const resolved ="))

const lineOf = (text: string, at: number) => text.slice(0, at).split("\n").length

/**
 * Every query is defined in lib/queries.ts, and a query of a time range only through `rangeQuery` or
 * `rangeInfiniteQuery`, which set `refetchInterval` with `pollEvery(range, ms)`: a window in the past is
 * settled, so its data is not polled. A source scan and not a type, because TanStack takes any
 * `readonly unknown[]` as a key and `range.value` is a plain string, so no type tells a key that holds a
 * range from one that doesn't.
 */
describe("queries rule", () => {
  it("defines a query only in lib/queries.ts", () => {
    const wrong = others.flatMap((f) =>
      [...f.text.matchAll(/\bqueryFn:|\bqueryKey: \[|\brefetchInterval:/g)].map(
        (m) => `${f.name}:${lineOf(f.text, m.index)}`,
      ),
    )
    expect(wrong).toEqual([])
  })

  it("keeps a range out of every key but the ones rangeQuery builds", () => {
    expect(helpers).toContain("pollEvery(range, ms)")
    const rest = queries.text.replace(helpers, "")
    const wrong = [...rest.matchAll(/\brange\.value\b|queryKey: [^\n]*\brange\b/g)].map(
      (m) => `lib/queries.ts:${lineOf(rest, m.index)}`,
    )
    expect(wrong).toEqual([])
  })

  it("reads range.value nowhere else to build a key", () => {
    const wrong = others.flatMap((f) =>
      [...f.text.matchAll(/queryKey[^\n]*\brange\.value\b/g)].map((m) => `${f.name}:${lineOf(f.text, m.index)}`),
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
