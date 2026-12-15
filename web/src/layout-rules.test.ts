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
  "pages/host-pages.tsx": "the Device and Local Host detail pages are all tiles",
  "pages/remote-pages.tsx": "the Remote IP detail page is all tiles",
  "pages/snmp-pages.tsx": "the SNMP device page is tiles",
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

/** Roughly how long a `{...}` is on screen: its longest string (the longest branch of a condition), or 12 characters for a value. */
function expressionLength(expr: string): number {
  const literals = [...expr.matchAll(/"([^"]*)"|`([^`]*)`|'([^']*)'/g)].map((m) => (m[1] ?? m[2] ?? m[3]).length)
  return Math.max(12, ...literals)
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

function descriptions(text: string): string[] {
  const found: string[] = []
  for (const m of text.matchAll(/\bdescription=(?:"([^"]*)"|\{)/g)) {
    if (m[1] !== undefined) {
      found.push(m[1])
      continue
    }
    let depth = 1
    let i = m.index! + m[0].length
    const start = i
    for (; i < text.length && depth > 0; i++) depth += text[i] === "{" ? 1 : text[i] === "}" ? -1 : 0
    const inner = text.slice(start, i - 1)
    // A fragment is JSX text; anything else is one expression.
    found.push(inner.trimStart().startsWith("<") ? inner : `{${inner}}`)
  }
  for (const m of text.matchAll(/<CardDescription\b[^>]*>([\s\S]*?)<\/CardDescription>/g)) found.push(m[1])
  return found
}

const shown = (d: string) => shownLength(d.replace(/\s+/g, " "))

describe("explanations on demand", () => {
  it(`keeps every description to ${maxDescription} characters: the rest is an InfoHint`, () => {
    const long = files
      .filter((f) => !(f.name in longDescriptions))
      .flatMap((f) =>
        descriptions(f.text)
          .map((d) => ({ d: d.replace(/\s+/g, " "), n: shown(d) }))
          .filter((x) => x.n > maxDescription)
          .map((x) => `${f.name} (${x.n}): ${x.d.slice(0, 60)}`),
      )
    expect(long).toEqual([])
  })

  it("keeps every long-description exception alive", () => {
    const stale = Object.keys(longDescriptions).filter((name) => {
      const f = files.find((x) => x.name === name)
      return !f || !descriptions(f.text).some((d) => shown(d) > maxDescription)
    })
    expect(stale).toEqual([])
  })
})
