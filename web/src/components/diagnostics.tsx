import { useQuery } from "@tanstack/react-query"

import { LogBrowser } from "@/components/log-browser"
import { SystemLogSettings } from "@/components/system-log-level"
import { formatNumber } from "@/lib/format"
import { systemLogsApi } from "@/lib/logs"
import { systemLogLevelQuery } from "@/lib/queries"

/**
 * Settings, Diagnostics: Flowmon's own logs. The level and retention rows sit above the same table,
 * filters, Live tail and Sessions as the Logs page, reading the ring buffer (then the Log Store)
 * instead of the Log Store. The component of a record is its App, so the App menu is called
 * Component, and Host, Unit and Container, which are the same for every record, are left out.
 */
export function Diagnostics() {
  const level = useQuery(systemLogLevelQuery())
  const state = level.data
  return (
    <>
      <SystemLogSettings query={level} />
      <LogBrowser
        api={systemLogsApi}
        hide={["source", "host", "unit", "container"]}
        labels={{ app: "Component" }}
        downloadAs="flowmon-system-logs"
        notes={(cutShort) => (
          <>
            {cutShort.has("store") && (
              <p className="text-xs text-muted-foreground">The Log Store couldn't be read, so only what is in memory is shown: the newest records since Flowmon started.</p>
            )}
            {state && (
              <p className="text-xs text-muted-foreground">
                The page reads the last {formatNumber(state.ring.size)} records from memory ({formatNumber(state.ring.len)} now), so it works even when the Log Store doesn't; older ones come from the Log Store.
                {state.dropped > 0 && <> The Log Store's queue turned away {formatNumber(state.dropped)} records since start; they are in the memory buffer and on stdout.</>}
              </p>
            )}
          </>
        )}
      />
    </>
  )
}
