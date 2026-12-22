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

/**
 * The source between an opening tag and its closing tag, or undefined for a tag that closes
 * itself. Nesting of the same tag is counted.
 */
function elementBody(tag: string, after: string): string | undefined {
  const name = /^<([\w.]+)/.exec(tag)?.[1]
  if (!name || tag.endsWith("/>")) return undefined
  const same = new RegExp(`<${name.replace(".", "\\.")}(?![\\w.])|</${name.replace(".", "\\.")}>`, "g")
  let depth = 1
  for (const m of after.matchAll(same)) {
    depth += m[0].startsWith("</") ? -1 : 1
    if (depth === 0) return after.slice(0, m.index)
  }
  return after
}

/** The opening tag around each place `needle` (a global pattern) matches in a tag's attributes, braces and strings inside it skipped. */
function openingTags(text: string, needle: RegExp): string[] {
  return openingElements(text, needle).map((e) => e.tag)
}

/** As openingTags, with each element's body (see elementBody). */
function openingElements(text: string, needle: RegExp): { tag: string; body?: string }[] {
  const tags: { tag: string; body?: string }[] = []
  for (const { index: at } of text.matchAll(needle)) {
    const start = text.lastIndexOf("<", at)
    let depth = 0
    let end = start
    for (; end < text.length; end++) {
      const c = text[end]
      if (c === "{") depth++
      else if (c === "}") depth--
      else if (c === ">" && depth === 0) break
    }
    const tag = text.slice(start, end + 1)
    tags.push({ tag, body: elementBody(tag, text.slice(end + 1)) })
  }
  return tags
}

/**
 * A box that scrolls is reached by the keyboard only when it takes focus, and a screen reader
 * says what it is only when it has a name. Exempt are a tab list or a nav, and a box that holds
 * a component or a control: its fields, links and items take focus and scroll themselves into
 * view. A box that closes itself gets its children from its caller, which is checked instead.
 * A box that scrolls sideways gets neither exemption: a wide table inside it still needs the box
 * to take focus.
 */
const unreachableScrollBoxes = (text: string) =>
  openingElements(text, /(?<![\w-])overflow-(?:x-|y-)?(?:auto|scroll)(?![\w-])/g)
    .filter(
      ({ tag, body }) =>
        !/^<(?:Tabs\.List|TabsList|nav)\b/.test(tag) &&
        !(/\btabIndex=/.test(tag) && /\baria-label(?:ledby)?=/.test(tag)) &&
        (/(?<![\w-])overflow-x-(?:auto|scroll)(?![\w-])/.test(tag) ||
          (body !== undefined && !/<(?:[A-Z][\w.]*|a|button|input|select|textarea|summary)(?![\w.-])/.test(body))),
    )
    .map((e) => e.tag)

/**
 * Opening tags that a screen reader has to see, a heading or anything with a role or a name, but
 * that say `display: contents`: older Safari drops such an element from the accessibility tree.
 */
const contentsLandmarks = (text: string) =>
  openingTags(text, /(?<![\w-])contents(?![\w-])/g).filter(
    (tag) =>
      /\bclassName=(?:"|\{?[^>]*["'`])[^"'`]*(?<![\w-])contents(?![\w-])/.test(tag) &&
      (/^<(?:h[1-6]|Heading)\b/.test(tag) || /\b(?:role|aria-label|aria-labelledby)=/.test(tag)),
  )

describe("accessibility rules", () => {
  it("tells an element a screen reader needs from one it can skip, when it says display: contents", () => {
    expect(contentsLandmarks('<Heading aria-labelledby={id} className="contents">')).toHaveLength(1)
    expect(contentsLandmarks('<h3 className="contents">')).toHaveLength(1)
    expect(contentsLandmarks('<div role="group" className={cn("contents", x)}>')).toHaveLength(1)
    expect(contentsLandmarks('<div key={label} className="contents">')).toEqual([])
    expect(contentsLandmarks('<h3 className="flex min-w-0 flex-1">')).toEqual([])
  })

  it("keeps every heading and named element in the accessibility tree: none says display: contents", () => {
    const wrong = files.flatMap((f) => contentsLandmarks(f.text).map((tag) => `${f.name}: ${tag}`))
    expect(wrong).toEqual([])
  })

  it("tells a scroll box the keyboard can reach from one it can't", () => {
    expect(unreachableScrollBoxes('<div className="overflow-x-auto">')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div tabIndex={0} className="overflow-x-auto">')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div tabIndex={on ? 0 : undefined} aria-label={label} onScroll={() => {}} className="overflow-x-auto">')).toEqual([])
    expect(unreachableScrollBoxes('<nav aria-label="Tabs" className="flex overflow-x-auto">')).toEqual([])
    expect(unreachableScrollBoxes('<Tabs.List\n aria-label={label}\n className="overflow-x-auto">')).toEqual([])
    for (const scrolls of ["overflow-auto", "overflow-y-auto", "overflow-x-scroll", "overflow-scroll"]) {
      expect(unreachableScrollBoxes(`<pre className="max-h-96 ${scrolls}">`), scrolls).toHaveLength(1)
    }
    expect(unreachableScrollBoxes('<div className="overflow-hidden overflow-x-clip">')).toEqual([])
    expect(unreachableScrollBoxes('<div className="overflow-y-auto"><p>{text}</p></div>')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div className="overflow-y-auto">\n<div><Field id="a" /></div>\n</div>')).toEqual([])
    expect(unreachableScrollBoxes('<div className="overflow-y-auto"><div><a href="#x">x</a></div></div>')).toEqual([])
    expect(unreachableScrollBoxes('<div className="overflow-auto" {...props} />')).toEqual([])
    expect(unreachableScrollBoxes('<div className="overflow-auto"><div>a</div></div><Button />')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div className="overflow-x-auto"><Table><TableBody /></Table></div>')).toHaveLength(1)
    expect(unreachableScrollBoxes('<div className="overflow-x-auto" {...props} />')).toHaveLength(1)
  })

  it("lets the keyboard scroll every box that scrolls: it takes focus and has a name", () => {
    const wrong = files.flatMap((f) => unreachableScrollBoxes(f.text).map((tag) => `${f.name}: ${tag}`))
    expect(wrong).toEqual([])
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
