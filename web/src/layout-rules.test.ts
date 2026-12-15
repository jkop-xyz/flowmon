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
