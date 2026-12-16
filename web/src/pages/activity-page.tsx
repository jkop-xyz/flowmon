import { ActivityFeed } from "@/components/notification-activity"
import { Page } from "@/components/page"

/** Every Event Flowmon recorded, in Monitor: the daily feed of what happened on the network. */
export function ActivityPage() {
  return (
    <Page narrow>
      <ActivityFeed />
    </Page>
  )
}
