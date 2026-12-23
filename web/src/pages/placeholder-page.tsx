import { FileQuestion, Lock } from "lucide-react"

import { Link } from "@/components/link"
import { EmptyState, Page } from "@/components/page"
import { Button } from "@/components/ui/button"
import type { NavItem } from "@/lib/navigation"

/** Stand-in for a screen that hasn't been built yet. */
export function PlaceholderPage({ item }: { item: NavItem }) {
  return (
    <Page>
      <EmptyState icon={item.icon} title={`${item.title} is coming soon`}>
        <p>{item.summary}</p>
        <p>This screen isn't built yet.</p>
      </EmptyState>
    </Page>
  )
}

/** A page the user's role doesn't open: say so, where a missing page would say there's nothing there. */
export function NoAccessPage({ title }: { title: string }) {
  return (
    <Page>
      <EmptyState icon={Lock} title={`You don't have access to ${title}`} action={<OverviewButton />}>
        <p>Your role doesn't include it. An Admin can give you a role that does.</p>
      </EmptyState>
    </Page>
  )
}

function OverviewButton() {
  return (
    <Button asChild size="sm" variant="outline">
      <Link to="/">Go to the Overview</Link>
    </Button>
  )
}

export function NotFoundPage() {
  return (
    <Page>
      <EmptyState
        icon={FileQuestion}
        title="Page not found"
        action={<OverviewButton />}
      >
        <p>There's nothing at this address.</p>
      </EmptyState>
    </Page>
  )
}
