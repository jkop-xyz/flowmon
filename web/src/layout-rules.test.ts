import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

/**
 * One layout rule: a Card is a dashboard tile. Lists, tables and settings are Sections on
 * the page background, an add is an AddButton, a figure is a Stat (see components/page.tsx).
 * A file below may import Card because everything it draws with one is a tile or a sign-in box.
 */
const cardFiles: Record<string, string> = {
  "components/ui/card.tsx": "the Card itself",
  "pages/overview-page.tsx": "Overview tiles",
  "components/overview-network.tsx": "Overview tiles",
  "components/wan-load-card.tsx": "an Overview tile",
  "components/domains-card.tsx": "a tile on Overview and on a Device's page",
  "pages/dns-pages.tsx": "DNS is a dashboard of tiles",
  "components/host-activity.tsx": "the Activity tab of the Device and Local Host pages is tiles",
  "pages/device-page.tsx": "the Device detail page is all tiles",
  "pages/remote-pages.tsx": "the Remote IP detail page is all tiles",
  "pages/snmp-pages.tsx": "the SNMP device page is tiles",
  "components/talked-to.tsx": "the Talked to tile on the Device and Local Host pages",
  "components/log-link-cards.tsx": "tiles on the Device and Remote IP pages",
  "components/routeros-cards.tsx": "tiles on the SNMP device page",
  "pages/auth-pages.tsx": "sign-in and setup screens, outside the app layout",
}

describe("layout rule", () => {
  it("imports Card only where it is a dashboard tile", () => {
    const cardImports = files.filter((f) => /from "@\/components\/ui\/card"/.test(f.text)).map((f) => f.name)
    expect(cardImports.filter((name) => !(name in cardFiles))).toEqual([])
  })

  it("keeps every Card exception alive: a file that no longer imports Card is removed from the list", () => {
    const stale = Object.keys(cardFiles).filter((name) => {
      const f = files.find((x) => x.name === name)
      return name !== "components/ui/card.tsx" && !f?.text.includes('from "@/components/ui/card"')
    })
    expect(stale).toEqual([])
  })

  it("words every add as Add: no New, Create or bare Plus button text", () => {
    // A button that shows a plus icon reads "Add ...": the AddButton does it.
    const plusThenText = /<Plus\b[^>]*\/>\s*\n?\s*([A-Za-z][A-Za-z ]*)/g
    const wrong = files.flatMap((f) =>
      [...f.text.matchAll(plusThenText)]
        .filter((m) => !m[1].startsWith("Add"))
        .map((m) => `${f.name}: <Plus /> then "${m[1].trim()}"`),
    )
    expect(wrong).toEqual([])
  })

  it("has no sheet, button or heading that says New Thing", () => {
    // "New Rule" in JSX text or a string; lower-case words such as "New password" are labels.
    const newThing = /(?:>|["`])New [A-Z]\w*/g
    const wrong = files.flatMap((f) => [...f.text.matchAll(newThing)].map((m) => `${f.name}: ${m[0]}`))
    expect(wrong).toEqual([])
  })

  it("draws a figure only through Stat: its value styling lives in stat.tsx", () => {
    // Label over a semibold, tabular value is the Stat. Another file doing it is a second stat component.
    const own = files
      .filter((f) => f.name !== "components/stat.tsx")
      .filter((f) => /(?:font-semibold[^"`]*tabular-nums|tabular-nums[^"`]*font-semibold)/.test(f.text))
      .map((f) => f.name)
    expect(own).toEqual([])
  })

  it("boxes no form and draws no dashed frame: an add or edit form is flat, headed by a Section sub", () => {
    const boxedForm = /<form\b[^>]*className="[^"]*\b(?:border|rounded-\w+)\b/
    const wrong = files
      .filter((f) => boxedForm.test(f.text) || (/border-dashed/.test(f.text) && !/traffic-chart|ui\/chart/.test(f.name)))
      .map((f) => f.name)
    expect(wrong).toEqual([])
  })
})

/**
 * A data table goes through ResponsiveTable, which a phone shows as list rows instead of a
 * table that scrolls sideways. Only it draws the Table primitive. A file below still draws a
 * table of its own (or through DataTable, which is one): each is still to move over.
 */
const ownTables: Record<string, string> = {
  "components/bytes-table.tsx": "DataTable, the Devices and Remote IPs tables' frame",
  "components/host-activity.tsx": "a DataTable on the Device and Local Host pages",
  "components/talked-to.tsx": "the Talked to table, a DataTable",
  "pages/device-page.tsx": "a DataTable on the Device page",
  "pages/devices-page.tsx": "the Devices table, a DataTable",
  "pages/remote-ips-page.tsx": "the Remote IPs table",
  "pages/remote-pages.tsx": "the tables on the Remote IP page",
  "pages/dns-pages.tsx": "the DNS tables",
  "pages/snmp-pages.tsx": "the SNMP device page's tables",
  "components/snmp-section.tsx": "the SNMP table in Sources",
  "components/interfaces-section.tsx": "the interfaces table on the SNMP device page",
  "pages/exporter-page.tsx": "the Exporter page's tables",
  "components/users-card.tsx": "Settings, Users",
  "components/audit-log-card.tsx": "Settings, Audit log",
  "components/api-tokens-card.tsx": "the API tokens table",
  "components/service-names-card.tsx": "Settings, Service names",
  "components/collector-card.tsx": "the Collector card",
  "pages/settings-page.tsx": "a table in Settings",
  "pages/profile-page.tsx": "the profile page's table",
  "pages/classification-guide-page.tsx": "reference text: its cells are to wrap, not become list rows",
  "pages/mikrotik-guide-page.tsx": "reference text: its cells are to wrap, not become list rows",
}

/** Files that render a table themselves: the Table primitive, or DataTable, which wraps it. */
const drawsTable = (text: string) => /<(?:Table|DataTable)\b/.test(text)

describe("tables on a phone", () => {
  it("draws every data table through ResponsiveTable, so a phone gets list rows", () => {
    const own = files
      .filter((f) => drawsTable(f.text))
      .map((f) => f.name)
      .filter((name) => name !== "components/ui/table.tsx" && name !== "components/responsive-table.tsx" && !(name in ownTables))
    expect(own).toEqual([])
  })

  it("keeps every table exception alive: a file that went over to ResponsiveTable leaves the list", () => {
    const stale = Object.keys(ownTables).filter((name) => {
      const f = files.find((x) => x.name === name)
      return !f || !drawsTable(f.text)
    })
    expect(stale).toEqual([])
  })
})

/**
 * Explanations on demand: a card or section keeps one short line of description and the rest
 * goes behind an InfoHint (the `hint` of a Section or CollapsibleRow). 100 characters is one
 * line at the description's 80ch width in the page font (about 95 characters of prose); more
 * than that runs to a second line on a phone and pushes the data down.
 */
const maxDescription = 100

/** Where the whole text has to be read at once: first run and the sign-in screens. Empty states aren't descriptions. */
const longDescriptions: Record<string, string> = {
  "pages/auth-pages.tsx": "sign-in, setup and password screens: a new operator reads every word before the first login",
}

const stringLiteral = /"([^"]*)"|`([^`]*)`|'([^']*)'/g

/** A string literal as shown: a template's `${...}` counts as a 12-character value. */
const literalLength = (m: RegExpMatchArray) => (m[1] ?? (m[2] ?? m[3]).replace(/\$\{[^}]*\}/g, "x".repeat(12))).length

/** Splits at the `+`s that are not inside a string, bracket or template. */
function splitPlus(expr: string): string[] {
  const parts: string[] = []
  let quote = ""
  let depth = 0
  let from = 0
  for (let i = 0; i < expr.length; i++) {
    const c = expr[i]
    if (quote) {
      if (c === "\\") i++
      else if (c === quote) quote = ""
    } else if (c === '"' || c === "'" || c === "`") quote = c
    else if ("([{".includes(c)) depth++
    else if (")]}".includes(c)) depth--
    else if (c === "+" && depth === 0) {
      parts.push(expr.slice(from, i))
      from = i + 1
    }
  }
  parts.push(expr.slice(from))
  return parts
}

/** The length of every string `const` in the scanned files, by name: the longest where two files share a name. */
const constLengths = new Map<string, number>()
for (const f of files) {
  for (const m of f.text.matchAll(/\bconst\s+(\w+)(?:\s*:[^=\n]+)?\s*=\s*((?:(?:"[^"\n]*"|`[^`]*`|'[^'\n]*')\s*\+?\s*)+)(?:as const)?\s*$/gm)) {
    const length = splitPlus(m[2]).reduce((n, term) => n + ([...term.matchAll(stringLiteral)].map(literalLength)[0] ?? 0), 0)
    constLengths.set(m[1], Math.max(length, constLengths.get(m[1]) ?? 0))
  }
}

/** Roughly how long a `{...}` is on screen: a `+` adds its terms; a term is its longest string (the longest branch of a condition), a named string const, or 12 characters for a value. */
function expressionLength(expr: string): number {
  return splitPlus(expr).reduce((n, term) => {
    const t = term.trim()
    const literals = [...t.matchAll(stringLiteral)].map(literalLength)
    return n + (constLengths.get(t) ?? Math.max(12, ...literals))
  }, 0)
}

/** True when the guard can tell how long a `{...}` description is: it holds a string or names a string const. */
const measurable = (expr: string) => /["'`]/.test(expr) || splitPlus(expr).some((t) => constLengths.has(t.trim()))

/**
 * A `description={...}` that is neither a fragment nor shows a string or string const can't be
 * measured. It has to be listed here, with where its length is measured instead.
 */
const unmeasured: Record<string, string> = {
  "pages/classification-guide-page.tsx: {description}": "the guide's Topic passes its caller's description on; the caller's is measured",
  "pages/mikrotik-guide-page.tsx: {description}": "the guide's Topic passes its caller's description on; the caller's is measured",
}

/** Roughly how many characters a description shows: JSX tags drop out, an expression counts as above. */
function shownLength(src: string): number {
  let out = 0
  let depth = 0
  let expr = ""
  for (let i = 0; i < src.length; i++) {
    const c = src[i]
    if (depth === 0 && c === "<") {
      i = src.indexOf(">", i)
      if (i < 0) break
    } else if (c === "{") {
      depth++
      if (depth > 1) expr += c
    } else if (c === "}") {
      depth--
      if (depth === 0) {
        out += expressionLength(expr)
        expr = ""
      } else expr += c
    } else if (depth > 0) expr += c
    else out += 1
  }
  return out
}

/** Every description in a file: a string, a JSX fragment, or one expression (`{...}` without a fragment in it). */
function descriptions(text: string): { text: string; expression?: string }[] {
  const found: { text: string; expression?: string }[] = []
  for (const m of text.matchAll(/\bdescription=(?:"([^"]*)"|\{)/g)) {
    if (m[1] !== undefined) {
      found.push({ text: m[1] })
      continue
    }
    let depth = 1
    let i = m.index! + m[0].length
    const start = i
    for (; i < text.length && depth > 0; i++) depth += text[i] === "{" ? 1 : text[i] === "}" ? -1 : 0
    const inner = text.slice(start, i - 1)
    // A fragment is JSX text; anything else is one expression.
    found.push(inner.trimStart().startsWith("<") ? { text: inner } : { text: `{${inner}}`, expression: inner.trim() })
  }
  for (const m of text.matchAll(/<CardDescription\b[^>]*>([\s\S]*?)<\/CardDescription>/g)) found.push({ text: m[1] })
  return found
}

const shown = (d: string) => shownLength(d.replace(/\s+/g, " "))

describe("explanations on demand", () => {
  it(`keeps every description to ${maxDescription} characters: the rest is an InfoHint`, () => {
    const long = files
      .filter((f) => !(f.name in longDescriptions))
      .flatMap((f) =>
        descriptions(f.text)
          .map((d) => ({ d: d.text.replace(/\s+/g, " "), n: shown(d.text) }))
          .filter((x) => x.n > maxDescription)
          .map((x) => `${f.name} (${x.n}): ${x.d.slice(0, 60)}`),
      )
    expect(long).toEqual([])
  })

  it("measures every description: an expression with no string in it is listed, with where it is measured", () => {
    const unknown = files.flatMap((f) =>
      descriptions(f.text)
        .filter((d) => d.expression !== undefined && !measurable(d.expression))
        .map((d) => `${f.name}: {${d.expression}}`)
        .filter((key) => !(key in unmeasured)),
    )
    expect(unknown).toEqual([])
  })

  it("keeps every unmeasured description alive", () => {
    const stale = Object.keys(unmeasured).filter((key) => {
      const [name, expression] = key.split(": ")
      const f = files.find((x) => x.name === name)
      return !f || !descriptions(f.text).some((d) => d.expression !== undefined && `{${d.expression}}` === expression)
    })
    expect(stale).toEqual([])
  })

  it("keeps every long-description exception alive", () => {
    const stale = Object.keys(longDescriptions).filter((name) => {
      const f = files.find((x) => x.name === name)
      return !f || !descriptions(f.text).some((d) => shown(d.text) > maxDescription)
    })
    expect(stale).toEqual([])
  })
})
