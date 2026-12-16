import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

const count = (text: string, pattern: RegExp) => [...text.matchAll(pattern)].length

/**
 * One loading rule: a query that keeps its previous data (`placeholderData`) shows the last range's
 * figures under the new label until the new ones arrive, so whatever draws it must say so. Each such
 * query is either read for `isPlaceholderData` (a Card's `refreshing`, a Page's `refreshing`, or a
 * `<Refreshing>`), or carries a `// not dimmed:` or `// dimmed by` note that says why it needn't.
 */
describe("loading rule", () => {
  it("dims what a query that keeps previous data draws, or says why not", () => {
    const wrong = files
      .filter((f) => !f.name.endsWith("refreshing.tsx"))
      .filter((f) => {
        const kept = count(f.text, /\bplaceholderData\b/g)
        const dimmed = count(f.text, /\bisPlaceholderData\b/g) + count(f.text, /\/\/ (?:not dimmed|dimmed by)\b/g)
        return kept > dimmed
      })
      .map((f) => f.name)
    expect(wrong).toEqual([])
  })
})
