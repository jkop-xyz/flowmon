import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

// A Tailwind palette colour used as a class: emerald-600, bg-red-500, border-l-amber-500.
const palette =
  /\b(?:red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|slate|gray|zinc|neutral|stone)-(?:50|100|200|300|400|500|600|700|800|900|950)\b/
// A colour written out: #2563eb, rgb(…), hsl(…), oklch(…).
const literal = /#[0-9a-fA-F]{6}\b|#[0-9a-fA-F]{3}\b(?!\w)|\b(?:rgb|hsl|oklch)a?\(/

// White and black are not in the palette list above but are just as raw: bg-white, text-black/50.
const plain = /\b(?:text|bg|border|ring|fill|stroke|from|to|via|outline|divide|shadow|decoration|accent|caret)-(?:white|black)\b/
// A named colour in a style or SVG attribute: color: "red", fill="white".
const named =
  /\b(?:color|backgroundColor|background|borderColor|outlineColor|fill|stroke)\s*[:=]\s*\{?\s*["'`](?:red|green|blue|orange|yellow|purple|pink|cyan|magenta|teal|navy|lime|maroon|olive|silver|aqua|fuchsia|brown|gold|crimson|tomato|coral|salmon|indigo|violet|gr[ae]y|white|black)["'`]/

/** A raw colour that is the point. Each names the rule, the file and exactly the text it excuses, with the reason; the rest of its line is still checked. */
type Exception = { rule: RegExp; file: string; line: RegExp; why: string }

const exceptions: Exception[] = [
  { rule: literal, file: "components/page.tsx", line: /\b(?:stroke|fill)="#[0-9a-fA-F]{3,6}"/, why: "the brand mark's own colours" },
  { rule: plain, file: "components/page.tsx", line: /\btext-white\b/, why: "the area chip: white on the area colour" },
  { rule: plain, file: "components/app-sidebar.tsx", line: /\btext-white\b/, why: "the area chip: white on the area colour" },
  { rule: literal, file: "components/two-factor-card.tsx", line: /\bfill="#(?:fff|000)"/, why: "a QR code that scanners need black on white" },
  { rule: literal, file: "components/ui/chart.tsx", line: /\[stroke='#[0-9a-fA-F]{3,6}'\]/, why: "recharts' own default colours, which these selectors override" },
  { rule: plain, file: "components/ui/dialog.tsx", line: /\bbg-black\/\d+/, why: "the scrim behind a dialog" },
  { rule: plain, file: "components/ui/sheet.tsx", line: /\bbg-black\/\d+/, why: "the scrim behind a sheet" },
  { rule: plain, file: "components/notification-reports.tsx", line: /\bbg-white\b/, why: "an email preview is a white page in any theme" },
]

/** The line with the text its exceptions excuse taken out. */
function withoutExcused(rule: RegExp, file: string, line: string) {
  return exceptions
    .filter((e) => e.rule === rule && e.file === file)
    .reduce((l, e) => l.replace(new RegExp(e.line.source, "g"), ""), line)
}

function hits(rule: RegExp) {
  return files.flatMap((f) =>
    f.text
      .split("\n")
      .flatMap((line, i) => (rule.test(withoutExcused(rule, f.name, line)) ? [`${f.name}:${i + 1}: ${line.trim()}`] : [])),
  )
}

describe("colour tokens", () => {
  it("uses no raw Tailwind palette colour: state, action and data colours are tokens from index.css", () => {
    expect(hits(palette)).toEqual([])
  })

  it("uses no bare white or black class outside the listed exceptions", () => {
    expect(hits(plain)).toEqual([])
  })

  it("writes no colour literal outside index.css and the listed exceptions", () => {
    expect(hits(literal)).toEqual([])
  })

  it("writes no named colour in a style prop or SVG attribute", () => {
    expect(hits(named)).toEqual([])
  })

  it("keeps every exception alive: one that matches nothing is removed", () => {
    const stale = exceptions.filter((e) => !files.some((f) => f.name === e.file && f.text.split("\n").some((l) => e.line.test(l))))
    expect(stale).toEqual([])
  })
})
