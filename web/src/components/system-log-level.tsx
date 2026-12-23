import { useQueryClient } from "@tanstack/react-query"
import { Archive, Gauge } from "lucide-react"
import { useState, type FormEvent } from "react"

import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { Field, FormActions, FormError, QueryError, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Status } from "@/components/status"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { formatNumber } from "@/lib/format"
import { useSaveMutation } from "@/lib/query-client"
import { systemLogLevelQuery } from "@/lib/queries"
import {
  levelSummary,
  levelDurations,
  logLevels,
  setSystemLogLevel,
  setSystemLogRetention,
  type LevelDuration,
  type SystemLogLevelQuery,
  type LogLevel,
  type SystemLogLevel,
} from "@/lib/system-logs"

/**
 * The two settings of Flowmon's own logs, as rows above the log lines: the level it logs at, which
 * opens by itself while a temporary level is on, and how long the Log Store keeps them.
 */
export function SystemLogSettings({ query }: { query: SystemLogLevelQuery }) {
  if (query.isPending) return <SectionSkeleton rows={2} />
  if (query.isLoadingError) return <QueryError title="Couldn't load the log settings" error={query.error} />
  const state = query.data
  const level = levelSummary(state)
  const days = state.effectiveRetentionDays
  return (
    <>
      <RefreshError what="the log settings" query={query} />
      <RowList>
        <CollapsibleRow
          id="log-level"
          icon={<Gauge />}
          title="Log level"
          subtitle="Turn on Debug to troubleshoot without restarting Flowmon."
          summary={<Status tone={level.temporary ? "warning" : "idle"} label={level.label} detail={level.detail} />}
          attention={level.temporary}
          hint={
            <>
              It goes back to the level Flowmon started with by itself, so debug logging isn't left on by mistake. The change
              applies to the container's own log (<code className="font-mono">docker logs</code>) too, and goes in the audit log.
            </>
          }
        >
          <LevelForm state={state} />
        </CollapsibleRow>
        <CollapsibleRow
          id="log-retention"
          icon={<Archive />}
          title="Keep Flowmon's logs"
          subtitle="How long the Log Store keeps them."
          summary={<Status tone="idle" label={`${formatNumber(days)} ${days === 1 ? "day" : "days"}`} />}
        >
          <RetentionForm state={state} />
        </CollapsibleRow>
      </RowList>
    </>
  )
}

function LevelForm({ state }: { state: SystemLogLevel }) {
  const client = useQueryClient()
  const [level, setLevel] = useState<LogLevel>(state.level === "debug" ? "info" : "debug")
  const [duration, setDuration] = useState<LevelDuration>("15m")
  const mutation = useSaveMutation({
    mutationFn: () => setSystemLogLevel(level, duration),
    onSuccess: (s) => client.setQueryData(systemLogLevelQuery().queryKey, s),
  }, { success: "Log level set.", failed: "Couldn't set the log level" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    mutation.mutate()
  }
  return (
    <>
      <form noValidate onSubmit={submit} className="flex flex-wrap items-end gap-3">
        <Field id="sl-level" label="Set the level to">
          <Select value={level} onValueChange={(v) => setLevel(v as LogLevel)}>
            <SelectTrigger id="sl-level" size="sm" className="w-32 capitalize">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {logLevels.map((l) => (
                <SelectItem key={l} value={l} className="capitalize">
                  {l}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <Field id="sl-duration" label="Keep it">
          <Select value={duration} onValueChange={(v) => setDuration(v as LevelDuration)}>
            <SelectTrigger id="sl-duration" size="sm" className="w-44">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {levelDurations.map((d) => (
                <SelectItem key={d.value} value={d.value}>
                  {d.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <Button type="submit" size="sm" disabled={mutation.isPending}>
          Apply
        </Button>
      </form>
      <FormError error={mutation.error} />
    </>
  )
}

/** How long the Log Store keeps Flowmon's own logs. It is set here, not under Settings, Retention. */
function RetentionForm({ state }: { state: SystemLogLevel }) {
  const client = useQueryClient()
  const [days, setDays] = useState(String(state.retentionDays))
  const mutation = useSaveMutation({
    mutationFn: () => setSystemLogRetention(Number(days)),
    onSuccess: (s) => client.setQueryData(systemLogLevelQuery().queryKey, s),
  }, { success: "Retention saved.", failed: "Couldn't save the retention" })
  const changed = Number(days) !== state.retentionDays
  return (
    <form
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        mutation.mutate()
      }}
      className="flex flex-wrap items-end gap-3"
    >
      <Field
        id="sl-retention"
        label="Keep Flowmon's logs in the Log Store for (days)"
        hint={`At most ${formatNumber(state.logsRetentionDays)} days: the Logs retention (Settings, Retention) caps it, and so does the disk budget (FLOWMON_LOG_STORE_MAX_GB), which can drop days sooner. In effect: ${formatNumber(state.effectiveRetentionDays)} days.`}
      >
        <Input id="sl-retention" type="number" inputMode="numeric" min={1} max={state.logsRetentionDays} step={1} value={days} onChange={(e) => setDays(e.target.value)} className="h-8 w-28" />
      </Field>
      <FormActions>
        <Button type="submit" size="sm" variant="outline" disabled={!changed || mutation.isPending}>
          Save
        </Button>
      </FormActions>
      <FormError error={mutation.error} />
    </form>
  )
}
