import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))
/** The table primitive itself writes a bare <th>; its callers are what is checked. */
const tableFiles = files.filter((f) => f.name !== "components/ui/table.tsx")

/**
 * Header cells with nothing in them and no aria-label: <TableHead />, <TableHead className="w-0"></TableHead>
 * or <TableHead>{""}</TableHead>. A screen reader reads "column header" and nothing else.
 */
const unnamedHeaders = (text: string) => {
  const empty = /<(TableHead|th)\b([^>]*?)(?:\/>|>\s*(?:\{\s*(?:""|''|``)?\s*\}\s*)?<\/\1>)/g
  return [...text.matchAll(empty)].filter((m) => !/\baria-label(?:ledby)?=/.test(m[2])).map((m) => m[0])
}

describe("accessibility rules", () => {
  it("tells a nameless header cell from a named one", () => {
    expect(unnamedHeaders('<TableHead aria-label="Actions" />')).toEqual([])
    expect(unnamedHeaders('<TableHead aria-label="Actions"></TableHead><TableHead>Name</TableHead>')).toEqual([])
    expect(unnamedHeaders("<TableHead />")).toHaveLength(1)
    expect(unnamedHeaders('<TableHead className="w-0"></TableHead>')).toHaveLength(1)
    expect(unnamedHeaders('<TableHead>{""}</TableHead>')).toHaveLength(1)
    expect(unnamedHeaders("<th>{''}</th>")).toHaveLength(1)
  })

  it("gives every table header cell a name: a column with no title says what it holds in sr-only text", () => {
    const wrong = tableFiles.flatMap((f) => unnamedHeaders(f.text).map((h) => `${f.name}: ${h}`))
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
