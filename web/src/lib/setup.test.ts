import { describe, expect, it } from "vitest"

import type { ExporterStatus } from "@/lib/api"
import { droppedCount } from "@/lib/setup"

const withDeviations = (counts: Record<string, number>) =>
  ({ deviations: Object.entries(counts).map(([kind, count]) => ({ kind, count })) }) as unknown as ExporterStatus

describe("droppedCount", () => {
  it("counts the deviations that lose Flows", () => {
    expect(droppedCount(withDeviations({ unknown_template: 3, truncated_record: 2, decoder_panic: 1 }))).toBe(6)
  })
  it("leaves out the ones that lose nothing", () => {
    expect(
      droppedCount(
        withDeviations({ exporter_restarted: 4, nonzero_padding: 5, template_withdrawal_ignored: 6, sequence_gap: 7, unknown_template: 1 }),
      ),
    ).toBe(1)
  })
  it("is zero with no deviations", () => {
    expect(droppedCount(withDeviations({}))).toBe(0)
  })
})
