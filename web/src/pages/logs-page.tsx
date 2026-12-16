import { ScrollText } from "lucide-react"
import { useMemo } from "react"
import { Link } from "react-router"

import { AddButton } from "@/components/add-button"
import { LogBrowser } from "@/components/log-browser"
import { EmptyState, Page } from "@/components/page"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { logsApi } from "@/lib/logs"
import { sourcesLink, useSources } from "@/lib/sources"

/** The kinds of log sender, each linking to its row on the Sources page. */
const senders = [
  ["otlp", "OTLP", "Stalwart and anything with an OpenTelemetry log exporter."],
  ["journal", "Journal", "A Podman server's systemd journal, through systemd-journal-upload."],
  ["syslog", "Syslog", "Routers and other devices, over UDP, TCP or TLS."],
] as const

/** Browse, search and follow Log Lines. */
export function LogsPage() {
  const canAdd = useCan("sources:write")
  const canSeeSystem = useCan("system:logs")
  const sources = useSources()
  const sourceNames = useMemo(() => new Map((sources.data?.sources ?? []).map((s) => [s.id, s.name])), [sources.data])
  const hasLogSource = (sources.data?.sources ?? []).some((s) => sources.data?.kinds.find((k) => k.name === s.kind)?.category === "logs")
  const logKind = sources.data?.kinds.find((k) => k.category === "logs")
  const addLink = logKind ? sourcesLink(logKind.name) : "/sources"
  const showEmpty = !hasLogSource && sources.isSuccess

  return (
    <Page
      className="max-w-none"
      actions={
        canAdd && <AddButton noun="log sender" to={addLink} />
      }
    >
      <LogBrowser
        api={logsApi}
        ownLines={canSeeSystem}
        sourceNames={sourceNames}
        emptyWhenNoLines={
          showEmpty ? (
            <EmptyState
              icon={ScrollText}
              title="No logs yet"
              action={
                <Button asChild size="sm" variant={canAdd ? "default" : "outline"}>
                  <Link to={addLink}>{canAdd ? "Add a log sender on the Sources page" : "See the Logs section of the Sources page"}</Link>
                </Button>
              }
            >
              <p>Flowmon collects logs from these senders, each added as a Data Source on the Sources page under Logs.</p>
              <ul className="list-disc pl-5">
                {senders.map(([kind, name, what]) => (
                  <li key={kind}>
                    <Link to={sourcesLink(kind)} className="font-medium text-foreground underline underline-offset-4">
                      {name}
                    </Link>
                    . {what}
                  </li>
                ))}
              </ul>
              {canSeeSystem && (
                <p>
                  <Link to="?own=1" className="underline underline-offset-4">
                    Show Flowmon's own lines
                  </Link>
                  , or its log level on{" "}
                  <Link to="/settings/diagnostics" className="underline underline-offset-4">
                    Settings, Diagnostics
                  </Link>
                  .
                </p>
              )}
            </EmptyState>
          ) : undefined
        }
      />
    </Page>
  )
}
