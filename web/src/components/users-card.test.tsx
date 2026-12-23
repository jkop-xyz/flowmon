// @vitest-environment jsdom
import { QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { MemoryRouter } from "react-router"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"

import { ConfirmProvider } from "@/components/confirm-dialog"
import { UsersCard } from "@/components/users-card"
import { createQueryClient } from "@/lib/query-client"
import { DESKTOP, PHONE, stubViewport } from "@/test/viewport"

const account = (id: string, username: string) => ({
  id, username, role: "admin", signIn: "password", disabled: false, mustChangePassword: false, lastLoginAt: null, createdAt: "2026-12-01T10:00:00Z", tokenCount: 0, twoFactor: false,
})

beforeEach(() => {
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (url === "/api/users") return new Response(JSON.stringify({ users: [account("1", "ann"), account("2", "bob")] }))
    if (url === "/api/auth/session") return new Response(JSON.stringify({ user: { username: "ann", role: "admin", permissions: ["read", "users:admin"] } }))
    return new Response("{}", { status: 404 })
  }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

describe("the users", () => {
  for (const [on, width] of [["a desktop", DESKTOP], ["a phone", PHONE]] as const) {
    it(`sends you to your Profile for your own password, and resets another's, on ${on}`, async () => {
      stubViewport(width)
      render(
        <QueryClientProvider client={createQueryClient()}>
          <MemoryRouter>
            <ConfirmProvider>
              <UsersCard />
            </ConfirmProvider>
          </MemoryRouter>
        </QueryClientProvider>,
      )
      await screen.findByText("(you)")
      if (width === PHONE) for (const name of [/^ann/, /^bob/]) await userEvent.click(screen.getByRole("button", { name }))
      const own = await screen.findByRole("link", { name: "Change your password on your Profile" })
      expect(own.getAttribute("href")).toBe("/profile#password")
      expect(screen.getByRole("button", { name: "Reset the password of bob" })).toBeTruthy()
      expect(screen.queryByRole("button", { name: "Reset the password of ann" })).toBeNull()
    })
  }
})
