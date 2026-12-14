import { describe, expect, it } from "vitest"

import { ruleFilterValue, ruleFilterView } from "@/lib/log-rule-filter"

describe("log Rule filter", () => {
  it("reads and writes the log search API's query string", () => {
    const view = ruleFilterView("severity=error&host=mail&field=event%3Dauth.failed")
    expect(view.severity).toBe("error")
    expect(view.host).toBe("mail")
    expect(view.fields).toEqual(["event=auth.failed"])
    expect(ruleFilterValue(view)).toBe("severity=error&host=mail&field=event%3Dauth.failed")
  })

  it("is empty for no filter, and drops what a Rule can't hold", () => {
    expect(ruleFilterValue(ruleFilterView(""))).toBe("")
    expect(ruleFilterValue({ ...ruleFilterView("q=x"), trace: "abc", group: "unit", session: "s" })).toBe("q=x")
  })
})
