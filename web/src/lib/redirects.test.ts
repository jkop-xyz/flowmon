import { matchPath } from "react-router"
import { expect, test } from "vitest"

import { oldUrlRedirects } from "@/lib/redirects"

test("each old URL redirects once, to a different place, and nothing redirects to another old URL", () => {
  const froms = oldUrlRedirects.map((r) => r.from)
  expect(new Set(froms).size).toBe(froms.length)
  for (const r of oldUrlRedirects) {
    expect(r.to).not.toBe(r.from)
    expect(froms.some((f) => matchPath(f, r.to))).toBe(false)
  }
})

test("the moved Settings pages keep a way in from their old URLs", () => {
  const to = (from: string) => oldUrlRedirects.find((r) => r.from === from)?.to
  expect(to("/settings/collector")).toBe("/exporters")
  expect(to("/settings/learning-period")).toBe("/notifications/rules")
  expect(to("/settings/databases")).toBe("/settings/stores")
})
