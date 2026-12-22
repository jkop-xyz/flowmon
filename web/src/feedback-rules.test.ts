import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.{ts,tsx}", "!./**/*.test.{ts,tsx}"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

/**
 * Whether a source line puts the `required` attribute on a JSX element (alone on its line, or
 * anywhere inside a tag) or passes it as a `required: true` prop. Strings are blanked first, so
 * "is required" in a label or a message doesn't count.
 */
export function setsRequired(line: string) {
  const code = line.replace(/"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|`(?:[^`\\]|\\.)*`/g, '""')
  return (
    /^\s+required(?:=\{[^}]*\})?\s*\/?>?\s*$/.test(code) ||
    /<[A-Za-z][\w.]*\s[^>]*\brequired(?=[\s=/>]|$)/.test(code) ||
    /\brequired:\s*(?:true\b|!0)/.test(code)
  )
}

/** A red paragraph that shows an error variable, or that a validity check puts up: a form error written by hand. */
const handWrittenError = /<p [^>]*text-destructive[^>]*>(?:\{\w*[eE]rror\}|[^<{]*(?:Enter|Fill in|Give) )/

/**
 * One feedback rule: a form says what is wrong under the field (see lib/field-errors.ts), so the
 * browser's validation bubbles never show. The browser's own dialogs (alert, confirm, prompt) are
 * barred by the `no-alert` lint rule; a destructive action asks with useConfirm.
 */
describe("feedback rule", () => {
  it("puts noValidate on every form, so errors are Flowmon's words under the field", () => {
    const wrong = files.flatMap((f) =>
      [...f.text.matchAll(/<form\b/g)]
        .filter((m) => !/noValidate/.test(f.text.slice(m.index, m.index + 400).split(/\n\s*>/)[0]))
        .map(() => f.name),
    )
    expect(wrong).toEqual([])
  })

  it("shows a form's error through FormError or FieldError, not a red paragraph of its own", () => {
    const wrong = files
      .filter((f) => f.name !== "components/page.tsx" && handWrittenError.test(f.text))
      .map((f) => f.name)
    expect(wrong).toEqual([])
  })

  it("sees a hand-written error in every shape it took", () => {
    for (const line of [
      '{error && <p className="text-sm text-destructive">{error}</p>}',
      '{ssoError && !mutation.error && <p className="text-sm text-destructive">{ssoError}</p>}',
      '{!valid && <p className="text-sm text-destructive">Enter a whole number up to 1,048,576, or leave it empty.</p>}',
    ]) {
      expect(handWrittenError.test(line), line).toBe(true)
    }
    expect(handWrittenError.test('<p className="pb-2 text-xs text-destructive">The stream dropped. Reconnecting.</p>')).toBe(false)
  })

  it("leaves a missing value to the form's own check, not the required attribute", () => {
    const wrong = files.filter((f) => f.text.split("\n").some(setsRequired)).map((f) => f.name)
    expect(wrong).toEqual([])
  })

  it("sees the required attribute in every shape it takes", () => {
    for (const line of [
      "          required",
      "          required={needed}",
      '<Input id="name" required />',
      '<Input required value={v} onChange={set} />',
      '<Input id="a" aria-label="Name" required>',
      "const props = { required: true }",
    ]) {
      expect(setsRequired(line), line).toBe(true)
    }
    for (const line of [
      '<Input aria-label="This is required" />',
      "<p>A name is required</p>",
      "required?: boolean",
      "const required = fields.filter(f => f.must)",
      'missing(name, "Name it, it is required.")',
    ]) {
      expect(setsRequired(line), line).toBe(false)
    }
  })
})

/** The body of `function name(` in the source files: from its line to the first line that is only `}`. */
function componentBody(name: string) {
  for (const f of files) {
    const at = f.text.search(new RegExp(`^(?:export )?function ${name}\\(`, "m"))
    if (at >= 0) return f.text.slice(at, f.text.indexOf("\n}\n", at))
  }
}

/**
 * The GuardedSheets whose form never reports its draft, by file and `thing`: such a sheet closes
 * on Escape and throws typed text away without asking. A form inside a sheet is a component it
 * renders directly, other than the Sheet parts.
 */
export function unguardedSheets() {
  return files.flatMap((f) =>
    [...f.text.matchAll(/<GuardedSheet\b[^]*?<\/GuardedSheet>/g)]
      .filter(([block]) => {
        const parts = [...block.matchAll(/<([A-Z]\w*)/g)].map((m) => m[1]).filter((n) => !/^(?:GuardedSheet|Sheet\w*)$/.test(n))
        return !parts.some((n) => /\buseDraft\(/.test(componentBody(n) ?? ""))
      })
      .map(([block]) => `${f.name}: ${/\bthing="([^"]+)"/.exec(block)?.[1] ?? block.slice(0, 60)}`),
  )
}

describe("a sheet that edits something", () => {
  it("asks before Escape throws a draft away: every GuardedSheet's form calls useDraft", () => {
    expect(files.some((f) => f.text.includes("<GuardedSheet"))).toBe(true)
    expect(unguardedSheets()).toEqual([])
  })
})
