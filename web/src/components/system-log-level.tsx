import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { Field, FormActions, FormError, QueryError, Section, SectionSkeleton } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { formatDateTime, formatNumber } from "@/lib/format"
import { saved } from "@/lib/query-client"
import {
  fetchSystemLogLevel,
  formatRevert,
  levelDurations,
  logLevels,
  setSystemLogLevel,
  setSystemLogRetention,
  systemLogLevelKey,
  type LevelDuration,
  type LogLevel,
  type SystemLogLevel,
} from "@/lib/system-logs"

/** The level Flowmon logs at now, when it goes back, and the switch for changing it for a while. */
export function SystemLogLevelCard() {
  const query = useQuery({ queryKey: systemLogLevelKey, queryFn: ({ signal }) => fetchSystemLogLevel(signal), refetchInterval: 15_000 })
  return (
    <Section
      title="Log level"
      description="Turn on Debug to troubleshoot without restarting Flowmon."
      hint={
        <>
          It goes back to the level Flowmon started with by itself, so debug logging isn't left on by mistake. The change
          applies to the container's own log (<code className="font-mono">docker logs</code>) too, and goes in the audit log.
        </>
      }
    >
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isError ? (
        <QueryError title="Couldn't load the log level" error={query.error} />
      ) : (
        <LevelDetails state={query.data} />
      )}
    </Section>
  )
}

function LevelDetails({ state }: { state: SystemLogLevel }) {
  const client = useQueryClient()
  const [level, setLevel] = useState<LogLevel>(state.level === "debug" ? "info" : "debug")
  const [duration, setDuration] = useState<LevelDuration>("15m")
  const mutation = useMutation({
    mutationFn: () => setSystemLogLevel(level, duration),
    onSuccess: (s) => client.setQueryData(systemLogLevelKey, s),
    meta: saved({ success: "Log level set.", failed: "Couldn't set the log level" }),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    mutation.mutate()
  }
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-sm" data-testid="level-status">
        <span>Logging at</span>
        <Badge variant={state.level === "debug" ? "default" : "secondary"} className="capitalize">
          {state.level}
        </Badge>
        {state.revertAt ? (
          <span className="text-muted-foreground">
            Back to <span className="capitalize">{state.base}</span> at {formatDateTime(state.revertAt)}, in {formatRevert(state.revertAt, state.now)}.
          </span>
        ) : state.level === state.base ? (
          <span className="text-muted-foreground">The level Flowmon started with.</span>
        ) : (
          <span className="text-muted-foreground">Until Flowmon restarts, then <span className="capitalize">{state.base}</span>.</span>
        )}
      </div>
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
      <RetentionForm state={state} />
      <p className="text-xs text-muted-foreground">
        The page reads the last {formatNumber(state.ring.size)} records from memory ({formatNumber(state.ring.len)} now), so it works even when the Log Store doesn't; older ones come from the Log Store.
        {state.dropped > 0 && <> The Log Store's queue turned away {formatNumber(state.dropped)} records since start; they are in the memory buffer and on stdout.</>}
      </p>
    </div>
  )
}

/** How long the Log Store keeps Flowmon's own logs. It is set here, not under Settings, Retention. */
function RetentionForm({ state }: { state: SystemLogLevel }) {
  const client = useQueryClient()
  const [days, setDays] = useState(String(state.retentionDays))
  const mutation = useMutation({
    mutationFn: () => setSystemLogRetention(Number(days)),
    onSuccess: (s) => client.setQueryData(systemLogLevelKey, s),
    meta: saved({ success: "Retention saved.", failed: "Couldn't save the retention" }),
  })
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
