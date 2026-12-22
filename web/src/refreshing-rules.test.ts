import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

const count = (text: string, pattern: RegExp) => [...text.matchAll(pattern)].length

const note = /\/\/ (?:not dimmed|dimmed by)\b/g

/** Each `const X = useQuery(…)` or `useInfiniteQuery(…)` in a file: what X is called and the call's text. */
function queryCalls(text: string) {
  const calls: { name: string; body: string; before: string }[] = []
  for (const m of text.matchAll(/const (\w+|\{[^}]*\}) = use(?:Infinite)?Query\(/g)) {
    let depth = 1
    let i = m.index + m[0].length
    while (i < text.length && depth > 0) {
      const c = text[i++]
      if (c === "(") depth++
      else if (c === ")") depth--
    }
    calls.push({ name: m[1], body: text.slice(m.index, i), before: text.slice(Math.max(0, m.index - 200), m.index) })
  }
  return calls
}

/**
 * One loading rule: a query that keeps its previous data (`placeholderData`) shows the last range's
 * figures under the new label until the new ones arrive, so whatever draws it must say so. Each such
 * query in a component is read for its own `isPlaceholderData` (a Card's `refreshing`, a Page's
 * `refreshing`, or a `<Refreshing>`), or carries a `// not dimmed:` or `// dimmed by` note that says why
 * it needn't. An exported query factory (`placeholderData` outside a `useQuery` call) is counted per
 * file against the reads and notes there.
 */
describe("loading rule", () => {
  const code = files.filter((f) => !f.name.endsWith("refreshing.tsx"))

  it("dims what each query that keeps previous data draws, or says why not", () => {
    const wrong = code.flatMap((f) =>
      queryCalls(f.text)
        .filter((q) => /\bplaceholderData\b/.test(q.body))
        .filter((q) => {
          const noted = new RegExp(note.source).test(q.body) || new RegExp(note.source).test(q.before)
          const read = q.name.startsWith("{") ? /\bisPlaceholderData\b/.test(q.name) : new RegExp(`\\b${q.name}\\.isPlaceholderData\\b`).test(f.text)
          return !read && !noted
        })
        .map((q) => `${f.name}: ${q.name}`),
    )
    expect(wrong).toEqual([])
  })

  it("dims what a query factory's previous data draws, or says why not", () => {
    const wrong = code
      .filter((f) => {
        const inCalls = queryCalls(f.text).reduce((n, q) => n + count(q.body, /\bplaceholderData\b/g), 0)
        const kept = count(f.text, /\bplaceholderData\b/g) - inCalls
        const dimmed = count(f.text, /\bisPlaceholderData\b/g) + count(f.text, note)
        return kept > dimmed
      })
      .map((f) => f.name)
    expect(wrong).toEqual([])
  })
})
