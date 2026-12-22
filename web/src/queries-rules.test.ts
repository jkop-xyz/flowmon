import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))
const queries = files.find((f) => f.name === "lib/queries.ts")!
const others = files.filter((f) => f !== queries)

const lineOf = (text: string, at: number) => text.slice(0, at).split("\n").length

/** Where a top-level statement of queries.ts starts: a declaration, or the comment above one. */
const topLevel = /^(?:export |const |function |type |\/\/|\/\*\*)/m

/** The exported factories of a queries.ts text, each with its whole text up to the next top-level statement. */
function factoriesOf(text: string) {
  return [...text.matchAll(/^export const (\w+) = /gm)].map((m) => {
    const rest = text.slice(m.index + m[0].length)
    const next = rest.search(topLevel)
    return { name: m[1], at: m.index, text: next < 0 ? rest : rest.slice(0, next) }
  })
}

/**
 * The factories that take a range but don't build their query through `rangeQuery` or
 * `rangeInfiniteQuery`: those two set the polling with `pollEvery`, so any other path polls a
 * window in the past.
 */
function unpolledRanges(text: string) {
  return factoriesOf(text)
    .filter((f) => /\bTimeRange\b/.test(f.text))
    .filter((f) => !/\brange(?:Infinite)?Query\(/.test(f.text) || /\b(?:query|infiniteQuery)Options\(/.test(f.text))
    .map((f) => `lib/queries.ts:${lineOf(text, f.at)} ${f.name}`)
}

/** Where a file outside queries.ts builds a query or spells a key itself, instead of reading `xQuery(...).queryKey` or `roots.x`. */
function ownQueries(name: string, text: string) {
  const own = /\bqueryFn:|\brefetchInterval:|\b(?:query|infiniteQuery)Options\(|\bqueryKey:\s*[[\x22'`]|QueryData\b(?:<[^>]*>)?\(\s*[[\x22'`]|\bqueryKey\[\d\]\s*[!=]==?\s*[\x22'`]/g
  return [...text.matchAll(own)].map((m) => `${name}:${lineOf(text, m.index)}`)
}

/**
 * Every query is defined in lib/queries.ts, and a query of a time range only through `rangeQuery` or
 * `rangeInfiniteQuery`, which set `refetchInterval` with `pollEvery(range, ms)`: a window in the past is
 * settled, so its data is not polled. A source scan and not a type, because TanStack takes any
 * `readonly unknown[]` as a key and `range.value` is a plain string, so no type tells a key that holds a
 * range from one that doesn't. The scan checks where a range enters, a factory that takes a `TimeRange`,
 * not how its key is spelled. A key built in a variable outside queries.ts still gets past it.
 */
describe("queries rule", () => {
  it("defines a query and spells a key only in lib/queries.ts", () => {
    expect(others.flatMap((f) => ownQueries(f.name, f.text))).toEqual([])
  })

  it("builds every factory that takes a range through rangeQuery or rangeInfiniteQuery", () => {
    expect(factoriesOf(queries.text).length).toBeGreaterThan(50)
    expect(queries.text).toMatch(/const pollOf = [^\n]*pollEvery\(range, ms\)/)
    expect(unpolledRanges(queries.text)).toEqual([])
  })

  it("catches a range that skips rangeQuery, however its key is written", () => {
    const helper = `
export const fooQuery = (window: TimeRange, exporter: string) =>
  queryOptions({
    queryKey: [
      "foo",
      window.value,
    ],
    queryFn: () => fetchFoo(window, exporter),
  })

// ---
export const barQuery = (r: TimeRange) => keyedBy(r)
`
    expect(unpolledRanges(helper)).toEqual(["lib/queries.ts:2 fooQuery", "lib/queries.ts:12 barQuery"])
    expect(unpolledRanges("export const ok = (range: TimeRange) =>\n  rangeQuery(range, 1000, (r) => [\"ok\", r], { queryFn })\n")).toEqual([])
  })

  it("catches a query or a spelled key outside queries.ts", () => {
    const text = [
      "useQuery(queryOptions({ queryKey: k, queryFn }))",
      "client.setQueryData<User>([\"profile\"], r)",
      "client.invalidateQueries({\n  queryKey:\n    [\"x\"] })",
      "q.queryKey[0] !== \"session\"",
      "client.setQueryData(profileQuery().queryKey, r)",
      "client.invalidateQueries({ queryKey: roots.users })",
    ].join("\n")
    expect(ownQueries("x.tsx", text)).toEqual(["x.tsx:1", "x.tsx:2", "x.tsx:4", "x.tsx:6"])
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
