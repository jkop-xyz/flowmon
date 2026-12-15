// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { RuleCard } from "@/components/notification-rules"
import type { NotificationRule } from "@/lib/api"

beforeEach(() => {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const rule = (batches: boolean): NotificationRule => ({
  id: "r1",
  template: "t",
  name: "New ASN Owner",
  sentence: "Tells you when a Device talks to a new ASN Owner.",
  kinds: [],
  builtin: true,
  enabled: true,
  recipients: [],
  cooldownSeconds: 600,
  batches,
  params: [],
  lastFired: null,
})

const renderRule = (batches: boolean) =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <ul>
          <RuleCard
            rule={rule(batches)}
            channels={[]}
            users={[]}
            setTold={() => {}}
            save={() => {}}
            saving={false}
            now={0}
            onEdit={() => {}}
            onEditMessage={() => {}}
            onDelete={() => {}}
          />
        </ul>
      </MemoryRouter>
    </QueryClientProvider>,
  )

describe("a Rule", () => {
  it("says on the Rule that it batches, since the page's hint no longer does per Rule", () => {
    renderRule(true)
    expect(screen.getByText(/batches within 10 min/)).toBeTruthy()
  })

  it("says nothing about batching when it doesn't", () => {
    renderRule(false)
    expect(screen.queryByText(/batches within 10 min/)).toBeNull()
  })
})
