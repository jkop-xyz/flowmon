import { Plus, ScrollText } from "lucide-react"
import { useMemo } from "react"
import { Link } from "react-router"

import { LogBrowser } from "@/components/log-browser"
import { EmptyState, Page } from "@/components/page"
import { Button } from "@/components/ui/button"
import { useCan } from "@/hooks/use-can"
import { logsApi } from "@/lib/logs"
import { sourcesLink, useSources } from "@/lib/sources"

const senders = [
  ["OTLP", "Stalwart and anything with an OpenTelemetry log exporter."],
  ["Journal", "A Podman server's systemd journal, through systemd-journal-upload."],
  ["Syslog", "Routers and other devices, over UDP, TCP or TLS."],
]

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
        canAdd && (
          <Button asChild size="sm" variant="outline">
            <Link to={addLink}>
              <Plus />
              Add log sender
            </Link>
          </Button>
        )
      }
    >
      {canSeeSystem && (
        <p className="text-sm text-muted-foreground">
          Flowmon's own logs are on{" "}
          <Link to="/system-logs" className="underline underline-offset-4">
            System logs
          </Link>
          .
        </p>
      )}
      <LogBrowser
        api={logsApi}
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
                {senders.map(([name, what]) => (
                  <li key={name}>
                    <strong className="font-medium text-foreground">{name}.</strong> {what}
                  </li>
                ))}
              </ul>
            </EmptyState>
          ) : undefined
        }
      />
    </Page>
  )
}
