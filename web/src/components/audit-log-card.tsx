import { useInfiniteQuery, useQueryClient } from "@tanstack/react-query"
import { Download, History, KeyRound } from "lucide-react"
import { useState, type FormEvent } from "react"
import { useLocation } from "react-router"

import { Link } from "@/components/link"
import { Field, FormActions, FormError, QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Badge } from "@/components/ui/badge"
import { Button, buttonVariants } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ResponsiveTable } from "@/components/responsive-table"
import { useCan } from "@/hooks/use-can"
import { useOpenRows } from "@/hooks/use-open-rows"
import {
  actionLabel,
  auditExportURL,
  auditRanges,
  emptyAuditFilters,
  saveAuditRetention,
  targetLink,
  type AuditFilters,
  type AuditLinkState,
  type AuditRange,
} from "@/lib/audit"
import { cn } from "@/lib/utils"
import { useSaveMutation } from "@/lib/query-client"
import { auditPagesQuery, roots } from "@/lib/queries"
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

  const query = useInfiniteQuery(auditPagesQuery(applied, asOf))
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

      <RefreshError what="the audit log" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={4} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the audit log" error={query.error} />
      ) : entries.length === 0 ? (
        <p className="text-sm text-muted-foreground">Nothing recorded matches.</p>
      ) : (
        <ResponsiveTable
          listBelow={LG}
          label="Audit log"
          rows={entries}
          rowKey={(e) => String(e.id)}
          columns={[
            {
              id: "when",
              header: "When",
              className: "whitespace-nowrap text-muted-foreground",
              cell: (e) => <TimeAgo iso={e.at} now={query.dataUpdatedAt} />,
              phone: "value",
            },
            {
              id: "who",
              header: "Who",
              cell: (e) => (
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
              ),
              phone: { slot: "detail", cell: (e) => [e.username || "unknown", e.tokenName && `token "${e.tokenName}"`].filter(Boolean).join(" · ") },
            },
            {
              id: "action",
              header: "Action",
              className: "whitespace-nowrap",
              cell: (e) => (
                <>
                  {actionLabel(e.action)}
                  {e.outcome === "failed" && (
                    <Badge variant="destructive" className="ml-2">
                      Failed
                    </Badge>
                  )}
                </>
              ),
              phone: {
                slot: "title",
                cell: (e) => (
                  <>
                    {actionLabel(e.action)}
                    {e.outcome === "failed" && <span className="text-destructive"> · Failed</span>}
                  </>
                ),
              },
            },
            {
              id: "target",
              header: "Target",
              className: "max-w-56 break-all",
              cell: (e) => {
                const link = targetLink(e)
                return e.target ? (
                  link ? (
                    <Link to={link} className="font-mono text-ident underline-offset-4 hover:underline">
                      {e.target}
                    </Link>
                  ) : (
                    <span className="font-mono text-ident">{e.target}</span>
                  )
                ) : (
                  <span className="text-muted-foreground">{e.targetKind ?? ""}</span>
                )
              },
              phone: { slot: "detail", cell: (e) => e.target ?? e.targetKind },
            },
            {
              id: "summary",
              header: "What changed",
              className: "min-w-48 text-muted-foreground",
              cell: (e) => e.summary,
              phone: { slot: "body", cell: (e) => e.summary && <span className="text-muted-foreground">{e.summary}</span> },
            },
          ]}
          // A phone's row opens in place to all of what changed, where it came from and a link to its target.
          open={(e) => {
            const link = targetLink(e)
            return opens(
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
            )
          }}
        />
      )}
      {query.hasNextPage && (
        <div>
          <Button size="sm" variant="outline" onClick={() => query.fetchNextPage()} disabled={query.isFetchingNextPage}>
            Load more
          </Button>
          <FormError error={query.isFetchNextPageError ? query.error : null} />
        </div>
      )}
      {retentionDays !== undefined && <RetentionLine days={retentionDays} />}
    </Section>
  )
}

/** How long entries are kept, and a field to change it. */
function RetentionLine({ days }: { days: number }) {
  const queryClient = useQueryClient()
  const [value, setValue] = useState(String(days))
  const save = useSaveMutation({
    mutationFn: () => saveAuditRetention(Number(value)),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: roots.audit }),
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
