import { LogBrowser } from "@/components/log-browser"
import { Page } from "@/components/page"
import { SystemLogLevelCard } from "@/components/system-log-level"
import { systemLogsApi } from "@/lib/logs"

/**
 * Flowmon's own logs: the same table, filters, Live tail and Sessions as the Logs page,
 * reading the ring buffer (then the Log Store) instead of the Log Store. The component of a
 * record is its App, so the App menu is called Component and Host, Unit and Container,
 * which are the same for every record, are left out.
 */
export function SystemLogsPage() {
  return (
    <Page className="max-w-none">
      <SystemLogLevelCard />
      <LogBrowser
        api={systemLogsApi}
        hide={["source", "host", "unit", "container"]}
        labels={{ app: "Component" }}
        downloadAs="flowmon-system-logs"
        notes={(cutShort) =>
          cutShort.has("store") && (
            <p className="text-xs text-muted-foreground">The Log Store couldn't be read, so only what is in memory is shown: the newest records since Flowmon started.</p>
          )
        }
      />
    </Page>
  )
}
