import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query"
import { Download, History, KeyRound } from "lucide-react"
import { useState, type FormEvent } from "react"
import { Link, useLocation } from "react-router"

import { Field, FormActions, FormError, QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button, buttonVariants } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ResponsiveTable, type ListRow } from "@/components/responsive-table"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { useCan } from "@/hooks/use-can"
import { useOpenRows } from "@/hooks/use-open-rows"
import {
  actionLabel,
  auditExportURL,
  auditRanges,
  emptyAuditFilters,
  fetchAudit,
  saveAuditRetention,
  targetLink,
  type AuditEntry,
  type AuditFilters,
  type AuditLinkState,
  type AuditRange,
} from "@/lib/audit"
import { cn } from "@/lib/utils"
import { useSaveMutation } from "@/lib/query-client"
import { LG } from "@/hooks/use-min-width"

/** A link to the audit log filtered to one user or one target, for admins only. */
export function AuditHistoryLink({ filter, label = "History", className }: { filter: AuditLinkState; label?: string; className?: string }) {
  const allowed = useCan("users:admin")
  if (!allowed) return null
  return (
    <Link
      to="/settings/audit"
      state={filter}
      className={cn(buttonVariants({ variant: "outline", size: "sm" }), className)}
      aria-label={`${label}: ${filter.user ?? filter.target}`}
    >
      <History />
      {label}
    </Link>
  )
}

/** Settings → Access → Audit log: who changed what, when and from where. */
export function AuditLogCard() {
  const linked = (useLocation().state ?? {}) as AuditLinkState
  // What the fields hold as typed, and what is searched once the form is submitted.
  const [draft, setDraft] = useState<AuditFilters>({ ...emptyAuditFilters, range: linked.user || linked.target ? "all" : "30d", user: linked.user ?? "", target: linked.target ?? "" })
  const [applied, setApplied] = useState(draft)
  // Fixed per search, so loading more pages keeps counting back from the same moment.
  const [asOf, setAsOf] = useState(() => Date.now())

  const query = useInfiniteQuery({
    queryKey: ["audit", applied, asOf],
    queryFn: ({ signal, pageParam }) => fetchAudit(applied, asOf, pageParam, signal),
    initialPageParam: 0,
    getNextPageParam: (last, pages) => (last.hasMore ? pages.reduce((n, p) => n + p.entries.length, 0) : undefined),
  })
  const entries = query.data?.pages.flatMap((p) => p.entries) ?? []
  const opens = useOpenRows()
  const retentionDays = query.data?.pages[0]?.retentionDays

  const search = (e: FormEvent) => {
    e.preventDefault()
    setApplied(draft)
    setAsOf(Date.now())
  }
  const set = <K extends keyof AuditFilters>(key: K, value: AuditFilters[K]) => setDraft((d) => ({ ...d, [key]: value }))

  return (
    // The page's own title says Audit log, so the section has none.
    <Section
      hintLabel="the audit log"
      description="Every change made through Flowmon, each sign-in and each failed one."
      hint="It shows who did it, from where, and what changed. Secret values are never recorded."
      className="gap-4"
    >
      <form noValidate onSubmit={search} className="grid gap-3 sm:grid-cols-2 lg:grid-cols-4">
        <Field id="audit-user" label="User">
          <Input id="audit-user" value={draft.user} onChange={(e) => set("user", e.target.value)} placeholder="Any" autoComplete="off" />
        </Field>
        <Field id="audit-action" label="Action">
          <Input id="audit-action" value={draft.action} onChange={(e) => set("action", e.target.value)} placeholder="e.g. approve, auth login…" autoComplete="off" />
        </Field>
        <Field id="audit-target" label="Target">
          <Input id="audit-target" value={draft.target} onChange={(e) => set("target", e.target.value)} placeholder="An address, MAC or user" autoComplete="off" />
        </Field>
        <Field label="Time range">
          <Select value={draft.range} onValueChange={(v) => set("range", v as AuditRange)}>
            <SelectTrigger aria-label="Time range" className="w-full">
              <SelectValue>{auditRanges.find((r) => r.value === draft.range)?.label}</SelectValue>
            </SelectTrigger>
            <SelectContent>
              {auditRanges.map((r) => (
                <SelectItem key={r.value} value={r.value}>
                  {r.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <div className="sm:col-span-2 lg:col-span-4">
          <FormActions>
            <Button
              type="button"
              size="sm"
              variant="ghost"
              onClick={() => {
                setDraft(emptyAuditFilters)
                setApplied(emptyAuditFilters)
                setAsOf(Date.now())
              }}
            >
              Clear
            </Button>
            <a href={auditExportURL(applied, asOf)} download className={buttonVariants({ variant: "outline", size: "sm" })}>
              <Download />
              Export CSV
            </a>
            <Button type="submit" size="sm">
              Search
            </Button>
          </FormActions>
        </div>
      </form>

      {query.isPending ? (
        <SectionSkeleton rows={4} />
      ) : query.isError ? (
        <QueryError title="Couldn't load the audit log" error={query.error} />
      ) : entries.length === 0 ? (
        <p className="text-sm text-muted-foreground">Nothing recorded matches.</p>
      ) : (
        <ResponsiveTable
          listBelow={LG}
          label="Audit log"
          rows={entries}
          rowKey={(e) => String(e.id)}
          listRow={(e) => auditListRow(e, query.dataUpdatedAt, opens)}
          head={
            <TableRow>
              <TableHead>When</TableHead>
              <TableHead>Who</TableHead>
              <TableHead>Action</TableHead>
              <TableHead>Target</TableHead>
              <TableHead>What changed</TableHead>
            </TableRow>
          }
        >
          {entries.map((e) => (
            <AuditRow key={e.id} entry={e} now={query.dataUpdatedAt} />
          ))}
        </ResponsiveTable>
      )}
      {query.hasNextPage && (
        <div>
          <Button size="sm" variant="outline" onClick={() => query.fetchNextPage()} disabled={query.isFetchingNextPage}>
            Load more
          </Button>
        </div>
      )}
      {retentionDays !== undefined && <RetentionLine days={retentionDays} />}
    </Section>
  )
}

/**
 * An entry on a phone: the action and when, then who and its target, then what changed, cut to
 * three lines. It opens in place to all of what changed, where it came from and a link to its target.
 */
function auditListRow(e: AuditEntry, now: number, opens: ReturnType<typeof useOpenRows>): ListRow {
  const link = targetLink(e)
  return {
    title: (
      <>
        {actionLabel(e.action)}
        {e.outcome === "failed" && <span className="text-destructive"> · Failed</span>}
      </>
    ),
    value: <TimeAgo iso={e.at} now={now} />,
    detail: [e.username || "unknown", e.tokenName && `token "${e.tokenName}"`, e.target ?? e.targetKind].filter(Boolean).join(" · "),
    body: e.summary ? <span className="text-muted-foreground">{e.summary}</span> : undefined,
    ...opens(
      e.id,
      e.summary || e.clientIp || link ? (
        <div className="flex flex-col gap-1 text-sm">
          {e.clientIp && (
            <span>
              From <span className="font-mono">{e.clientIp}</span>
            </span>
          )}
          {link && (
            <Link to={link} className="self-start font-mono text-ident underline-offset-4 hover:underline">
              {e.target}
            </Link>
          )}
        </div>
      ) : null,
    ),
  }
}

function AuditRow({ entry: e, now }: { entry: AuditEntry; now: number }) {
  const link = targetLink(e)
  return (
    <TableRow>
      <TableCell className="whitespace-nowrap text-muted-foreground">
        <TimeAgo iso={e.at} now={now} />
      </TableCell>
      <TableCell>
        <div className="flex flex-col">
          <span className="font-medium">{e.username || "unknown"}</span>
          <span className="font-mono text-xs text-muted-foreground">{e.clientIp}</span>
          {e.tokenName && (
            <span className="flex items-center gap-1 text-xs text-muted-foreground">
              <KeyRound className="size-3" />
              token "{e.tokenName}"
            </span>
          )}
        </div>
      </TableCell>
      <TableCell className="whitespace-nowrap">
        {actionLabel(e.action)}
        {e.outcome === "failed" && (
          <Badge variant="destructive" className="ml-2">
            Failed
          </Badge>
        )}
      </TableCell>
      <TableCell className="max-w-56 break-all">
        {e.target ? (
          link ? (
            <Link to={link} className="font-mono text-ident underline-offset-4 hover:underline">
              {e.target}
            </Link>
          ) : (
            <span className="font-mono text-ident">{e.target}</span>
          )
        ) : (
          <span className="text-muted-foreground">{e.targetKind ?? ""}</span>
        )}
      </TableCell>
      <TableCell className="min-w-48 text-muted-foreground">{e.summary}</TableCell>
    </TableRow>
  )
}

/** How long entries are kept, and a field to change it. */
function RetentionLine({ days }: { days: number }) {
  const queryClient = useQueryClient()
  const [value, setValue] = useState(String(days))
  const save = useSaveMutation({
    mutationFn: () => saveAuditRetention(Number(value)),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["audit"] }),
  }, { success: "Audit retention saved.", failed: "Couldn't save the retention" })
  const valid = Number.isInteger(Number(value)) && Number(value) >= 1 && Number(value) <= 3650
  return (
    <form
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        save.mutate()
      }}
      className="flex flex-wrap items-end gap-2 border-t pt-4"
    >
      <Field id="audit-retention" label="Keep entries for (days)" hint="Older entries are deleted a whole day at a time.">
        <Input
          id="audit-retention"
          type="number"
          inputMode="numeric"
          min={1}
          max={3650}
          className="w-32"
          value={value}
          onChange={(e) => setValue(e.target.value)}
        />
      </Field>
      <Button type="submit" size="sm" variant="outline" disabled={!valid || value === String(days) || save.isPending}>
        Save
      </Button>
      <FormError error={save.error} />
    </form>
  )
}
