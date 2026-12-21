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

/** The opening tag around each place `needle` appears in a tag's attributes, braces and strings inside it skipped. */
function openingTags(text: string, needle: string): string[] {
  const tags: string[] = []
  for (let at = text.indexOf(needle); at >= 0; at = text.indexOf(needle, at + 1)) {
    const start = text.lastIndexOf("<", at)
    let depth = 0
    let end = start
    for (; end < text.length; end++) {
      const c = text[end]
      if (c === "{") depth++
      else if (c === "}") depth--
      else if (c === ">" && depth === 0) break
    }
    tags.push(text.slice(start, end + 1))
  }
  return tags
}

/**
 * A box that scrolls sideways is reached by the keyboard only when it takes focus, and a
 * screen reader says what it is only when it has a name. A tab list or a nav is exempt: its
 * tabs and links take focus and scroll themselves into view.
 */
const unreachableScrollBoxes = (text: string) =>
  openingTags(text, "overflow-x-auto").filter(
    (tag) => !/^<(?:Tabs\.List|TabsList|nav)\b/.test(tag) && !(/\btabIndex=/.test(tag) && /\baria-label(?:ledby)?=/.test(tag)),
  )

/** Files whose sideways-scrolling boxes don't take focus yet: each wraps a table that is to move to ResponsiveTable. */
const unreachableScrollFiles: Record<string, string> = {
  "components/api-tokens-card.tsx": "wraps the API tokens table",
  "components/interfaces-section.tsx": "wraps the interfaces table",
  "components/audit-log-card.tsx": "wraps the Audit log table",
  "components/bytes-table.tsx": "wraps DataTable",
  "components/collector-card.tsx": "wraps the Collector table",
  "components/snmp-section.tsx": "wraps the SNMP table",
  "components/users-card.tsx": "wraps the Users table",
  "components/service-names-card.tsx": "wraps the Service names table",
  "pages/classification-guide-page.tsx": "wraps the guide's table",
  "pages/dns-pages.tsx": "wraps the DNS tables",
  "pages/profile-page.tsx": "wraps the profile page's table",
  "pages/exporter-page.tsx": "wraps the Exporter page's tables",
  "pages/mikrotik-guide-page.tsx": "wraps the guide's table",
  "pages/remote-ips-page.tsx": "wraps the Remote IPs table",
  "pages/snmp-pages.tsx": "wraps the SNMP device page's tables",
  "pages/remote-pages.tsx": "wraps a table on the Remote IP page",
  "pages/settings-page.tsx": "wraps a table in Settings",
}

describe("accessibility rules", () => {
  it("tells a scroll box the keyboard can reach from one it can't", () => {
    expect(unreachableScrollBoxes('<div className="overflow-x-auto">')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div tabIndex={0} className="overflow-x-auto">')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div tabIndex={on ? 0 : undefined} aria-label={label} onScroll={() => {}} className="overflow-x-auto">')).toEqual([])
    expect(unreachableScrollBoxes('<nav aria-label="Tabs" className="flex overflow-x-auto">')).toEqual([])
    expect(unreachableScrollBoxes('<Tabs.List\n aria-label={label}\n className="overflow-x-auto">')).toEqual([])
  })

  it("lets the keyboard scroll every box that scrolls sideways: it takes focus and has a name", () => {
    const wrong = files
      .filter((f) => !(f.name in unreachableScrollFiles))
      .flatMap((f) => unreachableScrollBoxes(f.text).map((tag) => `${f.name}: ${tag}`))
    expect(wrong).toEqual([])
  })

  it("keeps every scroll box exception alive", () => {
    const stale = Object.keys(unreachableScrollFiles).filter((name) => {
      const f = files.find((x) => x.name === name)
      return !f || unreachableScrollBoxes(f.text).length === 0
    })
    expect(stale).toEqual([])
  })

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
