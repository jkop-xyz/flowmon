import { NavLink, Navigate, useLocation, useParams } from "react-router"

import { LearningPeriodCard } from "@/components/collection-settings"
import { ChannelsTab } from "@/components/notification-channels"
import { ReportsTab } from "@/components/notification-reports"
import { RulesTab } from "@/components/notification-rules"
import { Page, WriteGate } from "@/components/page"
import { notificationTabs } from "@/lib/navigation"
import { cn } from "@/lib/utils"

type Tab = { id: string; title: string; content: React.ReactNode }

/** The three tabs. The URL carries the tab (/notifications/channels), so links to one work. */
const tabs: Tab[] = [
  {
    id: "rules",
    title: notificationTabs.rules,
    content: (
      <div className="flex flex-col gap-4">
        <WriteGate permission="settings:write">
          <LearningPeriodCard />
        </WriteGate>
        <WriteGate permission="rules:write">
          <RulesTab />
        </WriteGate>
      </div>
    ),
  },
  { id: "reports", title: notificationTabs.reports, content: <WriteGate permission="rules:write"><ReportsTab /></WriteGate> },
  { id: "channels", title: notificationTabs.channels, content: <WriteGate permission="channels:write"><ChannelsTab /></WriteGate> },
]

export function NotificationsPage() {
  const { tab: id = "" } = useParams()
  const { search } = useLocation()
  const tab = tabs.find((t) => t.id === id)
  if (!tab) return <Navigate to={{ pathname: "/notifications/rules", search }} replace />
  return (
    <Page narrow>
      <nav aria-label="Notifications" className="-mt-2 flex gap-1 overflow-x-auto overflow-y-hidden border-b">
        {tabs.map((t) => (
          <NavLink
            key={t.id}
            to={{ pathname: `/notifications/${t.id}`, search }}
            className={({ isActive }) =>
              cn(
                "shrink-0 border-b-2 border-transparent px-3 py-2 text-sm text-muted-foreground hover:text-foreground focus-visible:outline-offset-[-2px]",
                isActive && "border-primary font-medium text-foreground",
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
