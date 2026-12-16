import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))
/** The table primitive itself writes a bare <th>; its callers are what is checked. */
const tableFiles = files.filter((f) => f.name !== "components/ui/table.tsx")

describe("accessibility rules", () => {
  it("gives every table header cell a name: a column with no title says what it holds in sr-only text", () => {
    // <TableHead /> or <TableHead className="w-0"></TableHead>: a screen reader reads "column header" and nothing else.
    const empty = /<(?:TableHead|th)\b[^>]*\/>|<(TableHead|th)\b[^>]*>\s*<\/\1>/g
    const wrong = tableFiles.flatMap((f) => [...f.text.matchAll(empty)].map((m) => `${f.name}: ${m[0]}`))
    expect(wrong).toEqual([])
  })

  it("has one main: the app shell's, or a screen outside the app's", () => {
    const owners = files.filter((f) => /<main\b/.test(f.text)).map((f) => f.name)
    expect(owners.sort()).toEqual(["components/app-layout.tsx", "pages/auth-pages.tsx"])
  })

  it("has one h1 per page, and only where a page's title is drawn", () => {
    const owners = files.filter((f) => /<h1\b|as="h1"/.test(f.text)).map((f) => f.name)
    expect(owners.sort()).toEqual(["components/page.tsx", "pages/auth-pages.tsx"])
  })
})
