import { describe, expect, it } from "vitest"

// Vite hands tests every CSS file empty, ?raw too, so the tokens are read from disk. The name is
// a string so that the app's types, which leave Node out, don't need to know the module.
const fs: { readFileSync: (path: URL, encoding: "utf8") => string } = await import(/* @vite-ignore */ "node:fs" as string)
const css = fs.readFileSync(new URL("./index.css", import.meta.url), "utf8")

/** The custom properties a selector's block in index.css sets, by name. */
function tokens(selector: string): Record<string, string> {
  const start = css.indexOf(`\n${selector} {`)
  const block = css.slice(start, css.indexOf("\n}", start))
  return Object.fromEntries([...block.matchAll(/--([\w-]+):\s*([^;]+);/g)].map((m) => [m[1], m[2].trim()]))
}

type RGB = [number, number, number]

const encode = (x: number) => (x <= 0.0031308 ? 12.92 * x : 1.055 * x ** (1 / 2.4) - 0.055)
const decode = (x: number) => (x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4)

/** A token's colour in sRGB, 0 to 1: #rrggbb or oklch(L C h), the two forms index.css uses. */
function rgb(value: string): RGB {
  if (/^#[0-9a-f]{6}$/i.test(value)) return [1, 3, 5].map((i) => parseInt(value.slice(i, i + 2), 16) / 255) as RGB
  const m = value.match(/^oklch\(\s*([\d.]+)\s+([\d.]+)\s+([\d.]+)\s*\)$/)
  if (!m) throw new Error(`can't read the colour ${value}`)
  const [L, C, h] = m.slice(1).map(Number)
  const a = C * Math.cos((h * Math.PI) / 180)
  const b = C * Math.sin((h * Math.PI) / 180)
  const l = (L + 0.3963377774 * a + 0.2158037573 * b) ** 3
  const mm = (L - 0.1055613458 * a - 0.0638541728 * b) ** 3
  const s = (L - 0.0894841775 * a - 1.291485548 * b) ** 3
  const linear = [
    4.0767416621 * l - 3.3077115913 * mm + 0.2309699292 * s,
    -1.2684380046 * l + 2.6097574011 * mm - 0.3413193965 * s,
    -0.0041960863 * l - 0.7034186147 * mm + 1.707614701 * s,
  ]
  return linear.map((x) => encode(Math.min(1, Math.max(0, x)))) as RGB
}

/** `top` at `alpha` over `under`, as the browser composites sRGB colours. */
const over = (top: RGB, alpha: number, under: RGB) => top.map((v, i) => v * alpha + under[i] * (1 - alpha)) as RGB
const luminance = (c: RGB) => 0.2126 * decode(c[0]) + 0.7152 * decode(c[1]) + 0.0722 * decode(c[2])
function ratio(a: RGB, b: RGB) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

/**
 * Small red text, in each place it is drawn: on a card and the page (a ghost Delete button, a
 * Status), on a row that is hovered, in a destructive badge's tint, in the strongest tint red
 * text sits on (a severe log line's badge, a hovered destructive button or badge), and in a
 * destructive alert's description, which is 90 % red. Each must reach 4.5:1 (WCAG AA for small
 * text). A tint above strongTint fails: 0.2 in the light theme is 4.38:1, 0.25 in the dark 4.36:1.
 */
describe.each([
  { theme: "light", t: tokens(":root"), tint: 0.1, strongTint: 0.15 },
  { theme: "dark", t: { ...tokens(":root"), ...tokens(".dark") }, tint: 0.2, strongTint: 0.2 },
])("red text in the $theme theme", ({ t, tint, strongTint }) => {
  const red = rgb(t.destructive)
  const card = rgb(t.card)
  const cases: [string, RGB, RGB][] = [
    ["on a card", red, card],
    ["on the page", red, rgb(t.background)],
    ["on a hovered row", red, over(rgb(t.muted), 0.6, card)],
    ["in a destructive badge", red, over(red, tint, card)],
    ["in a severe badge or a hovered destructive button", red, over(red, strongTint, card)],
    ["in a destructive alert's description", over(red, 0.9, card), card],
  ]
  it.each(cases)("reaches 4.5:1 %s", (_, fg, bg) => {
    expect(ratio(fg, bg)).toBeGreaterThanOrEqual(4.5)
  })
})
