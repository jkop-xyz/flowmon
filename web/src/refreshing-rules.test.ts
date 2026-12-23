import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

const note = /\/\/ (?:not dimmed|dimmed by)\b/g

/** The names of the query factories in lib/queries.ts that keep the previous data while the next loads. */
const keeping = new Set(
  (files.find((f) => f.name === "lib/queries.ts")?.text ?? "")
    .split(/\nexport const /)
    .filter((part) => /\bkeep: true\b|\bplaceholderData\b/.test(part))
    .map((part) => part.split(/\s/)[0]),
)

/** Each `useQuery(factory(…))` or `useInfiniteQuery(factory(…))` of a keeping factory: what it is bound to, if anything, and the text around it. */
function keepingCalls(text: string) {
  return [...text.matchAll(/use(?:Infinite)?Query\((\w+)\(/g)]
    .filter((m) => keeping.has(m[1]))
    .map((m) => {
      const before = text.slice(Math.max(0, m.index - 200), m.index)
      return { bound: /const (\w+|\{[^}]*\}) = $/.exec(before)?.[1], before, factory: m[1] }
    })
}

/**
 * One loading rule: a query that keeps its previous data (`keep: true` in lib/queries.ts) shows the last
 * range's figures under the new label until the new ones arrive, so whatever draws it must say so. Each
 * such query in a component is read for its own `isPlaceholderData` (a Card's `refreshing`, a Page's
 * `refreshing`, or a `<Refreshing>`), or carries a `// not dimmed:` or `// dimmed by` note that says why
 * it needn't. A hook that returns the query unbound carries the note.
 */
describe("loading rule", () => {
  const code = files.filter((f) => !f.name.endsWith("refreshing.tsx") && f.name !== "lib/queries.ts")

  it("dims what each query that keeps previous data draws, or says why not", () => {
    const wrong = code.flatMap((f) =>
      keepingCalls(f.text)
        .filter((q) => {
          const noted = new RegExp(note.source).test(q.before)
          const read = !q.bound
            ? false
            : q.bound.startsWith("{")
              ? /\bisPlaceholderData\b/.test(q.bound)
              : new RegExp(`\\b${q.bound}\\.isPlaceholderData\\b|\\[[^\\]]*\\b${q.bound}\\b[^\\]]*\\]\\.some\\(\\(\\w+\\) => \\w+\\.isPlaceholderData\\)`).test(f.text)
          return !read && !noted
        })
        .map((q) => `${f.name}: ${q.bound ?? q.factory}`),
    )
    expect(wrong).toEqual([])
  })
})

/**
 * A refresh that fails keeps the data, so it must not take the page or a half-filled form with it: only
 * `isLoadingError` (nothing to show) puts an error in the place of the content, and a RefreshError above the
 * content says that the last refresh failed and how old the data is.
 */
describe("failed refresh rule", () => {
  const drawn = files.filter((f) => /^(?:components|pages)\//.test(f.name))

  it("replaces content with an error only when there is none", () => {
    const wrong = drawn.flatMap((f) => [...f.text.matchAll(/\b\w+\.isError(?= \?|\) (?:\{|return))/g)].map((m) => `${f.name}: ${m[0]}`))
    expect(wrong).toEqual([])
  })

  it("keeps what a hook gave out", () => {
    const hooks = files.filter((f) => /^(?:lib|hooks)\//.test(f.name))
    const wrong = hooks.flatMap((f) => [...f.text.matchAll(/\b\w+\.isError\) return\b/g)].map((m) => `${f.name}: ${m[0]}`))
    expect(wrong).toEqual([])
  })

  it("says so above content that a failed refresh left on screen", () => {
    // By component: two in one file often call their query the same.
    const parts = drawn.flatMap((f) => f.text.split(/\n(?=(?:export )?(?:function|const) )/).map((text) => ({ name: f.name, text })))
    const wrong = parts.flatMap((f) => {
      const said = [...f.text.matchAll(/<RefreshError\b[^]*?\/>/g)].map((m) => m[0]).join("\n")
      const replaced = new Set([...f.text.matchAll(/\b(\w+)\.isLoadingError(?: \?|\) (?:\{|return))/g)].map((m) => m[1]))
      return [...replaced].filter((q) => !new RegExp(`\\b${q}\\b`).test(said)).map((q) => `${f.name}: ${q}`)
    })
    expect(wrong).toEqual([])
  })
})
