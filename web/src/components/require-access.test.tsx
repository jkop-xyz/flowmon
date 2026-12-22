// @vitest-environment jsdom
import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { cleanup, render, screen } from "@testing-library/react"
import { MemoryRouter, Route, Routes } from "react-router"
import { afterEach, describe, expect, it } from "vitest"

import { RequireAccess } from "@/components/require-access"
import type { Permission } from "@/lib/auth"
import { NotFoundPage } from "@/pages/placeholder-page"

const viewer: Permission[] = ["read", "preferences:write"]
const operator: Permission[] = [...viewer, "labels:write", "notifications:mute", "rules:write", "logs:read"]

function renderAt(path: string, permissions: Permission[]) {
  const client = new QueryClient()
  client.setQueryData(["session"], { username: "sam", permissions })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}>
        <Routes>
          <Route element={<RequireAccess />}>
            <Route path="/logs" element={<p>Log lines</p>} />
            <Route path="/settings/users" element={<p>Users list</p>} />
            <Route path="/settings/audit" element={<p>Audit entries</p>} />
            <Route path="/settings/diagnostics" element={<p>Diagnostics lines</p>} />
          </Route>
          <Route path="*" element={<NotFoundPage />} />
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

afterEach(cleanup)

describe("a page the role doesn't open", () => {
  it.each([
    ["/logs", "Logs", "Log lines"],
    ["/settings/users", "Users", "Users list"],
    ["/settings/audit", "the Audit log", "Audit entries"],
    ["/settings/users/", "Users", "Users list"],
    ["/Settings/Users", "Users", "Users list"],
    ["/settings/audit/", "the Audit log", "Audit entries"],
    ["/settings/diagnostics/", "Diagnostics", "Diagnostics lines"],
    ["/LOGS", "Logs", "Log lines"],
    ["/logs/", "Logs", "Log lines"],
  ])("says a Viewer at %s has no access to %s, not that the page is missing", (path, title, content) => {
    renderAt(path, viewer)
    expect(screen.getByRole("heading", { name: `You don't have access to ${title}` })).toBeTruthy()
    expect(screen.queryByText(content)).toBeNull()
    expect(screen.queryByText(/Page not found/)).toBeNull()
    expect(screen.getByRole("link", { name: "Go to the Overview" }).getAttribute("href")).toBe("/")
  })

  it("opens for a role that holds it", () => {
    renderAt("/logs", operator)
    expect(screen.getByText("Log lines")).toBeTruthy()
  })

  it("still says Page not found where nothing is", () => {
    renderAt("/nowhere", viewer)
    expect(screen.getByRole("heading", { level: 2, name: "Page not found" })).toBeTruthy()
  })
})
