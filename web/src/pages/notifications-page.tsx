import { BellRing, CalendarClock, ListChecks } from "lucide-react"
import { NavLink, Navigate, useLocation, useParams } from "react-router"

import { ChannelsTab } from "@/components/notification-channels"
import { EmptyState, Page, WriteGate } from "@/components/page"
import { cn } from "@/lib/utils"

type Tab = { id: string; title: string; content: React.ReactNode }

/** The four tabs. The URL carries the tab (/notifications/channels), so links to one work. */
const tabs: Tab[] = [
  {
    id: "activity",
    title: "Activity",
    content: (
      <EmptyState icon={BellRing} title="Activity is coming">
        <p>Every Event Flowmon recorded, such as a new Device or Flows that stopped, with filters by kind and Device.</p>
      </EmptyState>
    ),
  },
  {
    id: "rules",
    title: "Rules",
    content: (
      <EmptyState icon={ListChecks} title="Rules are coming">
        <p>What to watch and whom to tell, such as a Device that sends more than 5 GB in an hour.</p>
      </EmptyState>
    ),
  },
  {
    id: "reports",
    title: "Reports",
    content: (
      <EmptyState icon={CalendarClock} title="Reports are coming">
        <p>Scheduled summaries, such as a weekly message with WAN usage, the busiest Devices and everything new.</p>
      </EmptyState>
    ),
  },
  { id: "channels", title: "Channels", content: <WriteGate permission="channels:write"><ChannelsTab /></WriteGate> },
]

export function NotificationsPage() {
  const { tab: id = "" } = useParams()
  const { search } = useLocation()
  const tab = tabs.find((t) => t.id === id)
  if (!tab) return <Navigate to={{ pathname: "/notifications/channels", search }} replace />
  return (
    <Page narrow>
      <nav aria-label="Notifications" className="-mt-2 flex gap-1 overflow-x-auto overflow-y-hidden border-b">
        {tabs.map((t) => (
          <NavLink
            key={t.id}
            to={{ pathname: `/notifications/${t.id}`, search }}
            className={({ isActive }) =>
              cn(
                "shrink-0 border-b-2 border-transparent px-3 py-2 text-sm text-muted-foreground hover:text-foreground",
                isActive && "border-area font-medium text-foreground",
              )
            }
          >
            {t.title}
          </NavLink>
        ))}
      </nav>
      {tab.content}
    </Page>
  )
}
