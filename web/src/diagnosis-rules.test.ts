import { describe, expect, it } from "vitest"

const raw = import.meta.glob<string>(["./**/*.tsx", "!./**/*.test.tsx"], {
  query: "?raw",
  import: "default",
  eager: true,
})
const files = Object.entries(raw).map(([name, text]) => ({ name: name.slice(2), text }))

/**
 * Whether a component shows an error's raw text itself: a Data Source health's `error`, a
 * Channel test's `message`, or a diagnosis's `raw`. Only components/diagnosis.tsx may, behind
 * "Technical details" or as an unknown error's text.
 *
 * A tripwire, not a proof: it knows the usual names for these fields, so text read through an
 * alias (`const t = c.lastTest; t.message`) or a destructured `{ error }` gets past it. A review
 * still checks new places that show a Source's or a Channel's error.
 */
export function showsRawError(text: string) {
  return (
    /\{\s*(?:[\w?]+\.)*(?:h|health)\??\.error\s*\}/.test(text) ||
    /\.health\??\.error\b/.test(text) ||
    /\blastTest\??\.message\b/.test(text) ||
    /\.diagnosis\??\.raw\b/.test(text)
  )
}

/** One rule: an error from a Data Source or a Channel is written as a diagnosis, through <Diagnosis>. */
describe("diagnosis rule", () => {
  it("shows every health error through <Diagnosis>, never as raw text", () => {
    const wrong = files.filter((f) => f.name !== "components/diagnosis.tsx" && showsRawError(f.text)).map((f) => f.name)
    expect(wrong).toEqual([])
  })

  it("sees a raw error in every shape it took", () => {
    for (const line of [
      // source-kind-row.tsx before diagnoses: the error in red after the time.
      '<TimeAgo iso={h.lastError} now={now} /> · <span className="text-destructive">{h.error}</span>',
      "if (h.state === \"failing\") return <>Polling fails: {h.error}</>",
      "error: s.health.error,",
      "{t.ok ? \"Test sent\" : c.lastTest.message}",
      "const why = c.lastTest?.message",
      "<code>{test.data.diagnosis.raw}</code>",
    ]) {
      expect(showsRawError(line), line).toBe(true)
    }
    for (const line of [
      "const diagnosis = diagnosisOf(h)",
      "{h.lastError && diagnosis && (",
      "<Diagnosis diagnosis={diagnosisOf(t)!} fixes={fixes} />",
      "<FormError error={test.error ?? save.error} />",
      "{test.data.message}",
    ]) {
      expect(showsRawError(line), line).toBe(false)
    }
  })
})
