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

/** Files where a literal is the point: the brand mark, a QR code that scanners need black on white, and recharts' own selectors. */
const literalExceptions = ["components/page.tsx", "components/two-factor-card.tsx", "components/ui/chart.tsx"]

describe("colour tokens", () => {
  it("uses no raw Tailwind palette colour: state, action and data colours are tokens from index.css", () => {
    const hits = files.flatMap((f) =>
      f.text.split("\n").flatMap((line, i) => (palette.test(line) ? [`${f.name}:${i + 1}: ${line.trim()}`] : [])),
    )
    expect(hits).toEqual([])
  })

  it("writes no colour literal outside index.css", () => {
    const hits = files
      .filter((f) => !literalExceptions.includes(f.name))
      .flatMap((f) =>
        f.text.split("\n").flatMap((line, i) => (literal.test(line) ? [`${f.name}:${i + 1}: ${line.trim()}`] : [])),
      )
    expect(hits).toEqual([])
  })
})
