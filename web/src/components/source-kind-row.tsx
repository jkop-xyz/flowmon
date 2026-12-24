import { useMutation, useQueryClient, type QueryClient } from "@tanstack/react-query"
import { Activity, Database, Lock, Network, RefreshCw, ScrollText, ShieldCheck, SquareTerminal, Trash2 } from "lucide-react"
import { useRef, useState, type FormEvent } from "react"
import { useSearchParams } from "react-router"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow, RowHelp, RowList } from "@/components/collapsible-row"
import { Diagnosis, TestOutcome } from "@/components/diagnosis"
import { KindEnabled, KindFields, KindName } from "@/components/kind-form"
import { Link } from "@/components/link"
import { useNavigate } from "@/hooks/use-navigate"
import { fixField, useKindForm, type KindDraft } from "@/lib/kind-form"
import { focusField, type DiagnosisFixes } from "@/lib/diagnosis"
import { FormActions, FormError, Section, TimeAgo } from "@/components/page"
import { NamedStatus, Status } from "@/components/status"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Switch } from "@/components/ui/switch"
import { afterLogDelete } from "@/lib/log-deletes"
import { deletedWords } from "@/lib/logs"
import { IssuedKey, ReceiveAddress } from "@/components/source-receive"
import { cn } from "@/lib/utils"
import {
  createSource,
  deleteSource,
  rotateSource,
  testSource,
  updateSource,
  type DataSource,
  type SourceInput,
  type SourceKind,
} from "@/lib/api"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { sourceStatus, statusWords } from "@/lib/status"
import { useSaveMutation } from "@/lib/query-client"
import {
  kindAnchor,
  fillsOf,
  kindDocs,
  kindPlural,
  kindSubtitle,
  kindSummary,
  pickedLocation,
  sourceEndpoint,
  sourceNote,
  } from "@/lib/sources"
import { roots, sourcesQuery } from "@/lib/queries"
import { withSaved } from "@/lib/saved"

/** After a save: what the server answered goes into the list at once, and the list is fetched again. */
function refreshSources(client: QueryClient, saved?: DataSource) {
  const { queryKey } = sourcesQuery()
  // A key Flowmon just made is shown once and never cached.
  if (saved) client.setQueryData(queryKey, (old) => old && { ...old, sources: withSaved(old.sources, { ...saved, generated: undefined })! })
  void client.invalidateQueries({ queryKey })
}

const kindIcons: Record<string, typeof Database> = {
  adguard: ShieldCheck,
  snmp: Network,
  syslog: ScrollText,
  journal: SquareTerminal,
  otlp: Activity,
}

/**
 * The sources of one kind, such as every AdGuard Home, as a row: closed until opened, open by itself while one fails.
 * Each source is a row inside it, and opening one shows its status and settings.
 * ?<kind>=<id> in the URL picks a source (a link from another page); "new" opens the add form, with
 * any fill.<key> params filled in.
 * Without sources:write it only shows them.
 */
export function SourceKindRow({
  kind,
  kindNames,
  sources,
  now,
}: {
  kind: SourceKind
  /** Every kind on the page: a pick in one kind clears the picks of the others. */
  kindNames: string[]
  sources: DataSource[]
  now: number
}) {
  const canWrite = useCan("sources:write")
  const [params] = useSearchParams()
  const navigate = useNavigate()
  // By source: a new number remounts its form, which resets it (Cancel, saving). Closing the row does
  // not, and the forms of other sources keep what was typed in them.
  const [resets, setResets] = useState<Record<string, number>>({})
  const reset = (id: string) => {
    setResets((old) => ({ ...old, [id]: (old[id] ?? 0) + 1 }))
    setCarried(undefined)
  }
  // What was typed into the add form while it was saving, for the form of the source it made.
  const [carried, setCarried] = useState<{ id: string; draft: KindDraft }>()
  // A key Flowmon just made is shown once, then forgotten.
  const [issued, setIssued] = useState<{ id: string; name: string; key: string }>()
  const picked = params.get(kind.name)
  const adding = canWrite && picked === "new"
  // Picking "new" again, with the form already there, keeps what was typed and only brings the row back.
  const pick = (id: string | null) => navigate(pickedLocation(params, kindNames, kind.name, id), { replace: true })
  const showIssued = (saved?: DataSource) => {
    const key = saved?.generated && Object.values(saved.generated)[0]
    if (saved && key) setIssued({ id: saved.id, name: saved.name, key })
  }
  const summary = kindSummary(sources)
  const Icon = kindIcons[kind.name] ?? Database
  const docs = kindDocs[kind.name]
  return (
    <CollapsibleRow
      id={kindAnchor(kind.name)}
      icon={<Icon />}
      title={kindPlural(kind)}
      subtitle={kindSubtitle(kind)}
      summary={<Status tone={summary.tone} label={summary.text} />}
      action={
        canWrite && (
          <AddButton short noun={kind.title} onClick={() => pick("new")} />
        )
      }
      attention={summary.tone === "failing"}
      targeted={adding || sources.some((s) => s.id === picked)}
    >
      {docs ? (
        <RowHelp href={docs} external full={sources.length === 0}>
          {kind.description}
        </RowHelp>
      ) : (
        <p className={cn("max-w-3xl text-sm text-muted-foreground", sources.length > 0 && "line-clamp-2")}>{kind.description}</p>
      )}
      {adding && (
        <Section sub title={`Add ${kind.title}`}>
          <SourceForm
            kind={kind}
            fill={fillsOf(params)}
            onSaved={(saved, { unsent, here }) => {
              setCarried(unsent && { id: saved.id, draft: unsent })
              // Carried text is brought into view, wherever the person is by now.
              pick(here || unsent ? saved.id : null)
            }}
            onIssued={showIssued}
            onCancel={() => pick(null)}
          />
        </Section>
      )}
      {sources.length > 0 ? (
        <RowList>
          {sources.map((s) => {
            const note = sourceNote(s, now)
            return (
              <CollapsibleRow
                key={s.id}
                size="sm"
                title={
                  <span className="flex items-center gap-2">
                    {s.name}
                    {s.locked && (
                      <Lock
                        className="size-3.5 shrink-0 text-muted-foreground"
                        aria-label="Set by environment variables"
                      />
                    )}
                  </span>
                }
                subtitle={<span className="font-mono text-xs">{sourceEndpoint(s, kind)}</span>}
                summary={<NamedStatus status={note.status} detail={note.detail} />}
                attention={s.health.state === "failing"}
                targeted={s.id === picked}
              >
                <SourceDetails source={s} kind={kind} now={now} canWrite={canWrite && !s.locked} />
                {issued?.id === s.id && (
                  <IssuedKey name={issued.name} secret={issued.key} kind={kind} onDone={() => setIssued(undefined)} />
                )}
                {canWrite && !s.locked && (
                  <SourceForm
                    key={`${s.id}/${resets[s.id] ?? 0}`}
                    kind={kind}
                    source={s}
                    draft={carried?.id === s.id ? carried.draft : undefined}
                    onSaved={(saved, { unsent, here }) => {
                      // With more typed meanwhile, the form stays as it is, and so does the focus.
                      if (unsent) return
                      if (here) pick(saved.id)
                      reset(s.id)
                    }}
                    onDeleted={() => picked === s.id && pick(null)}
                    onIssued={showIssued}
                    onCancel={() => reset(s.id)}
                  />
                )}
              </CollapsibleRow>
            )
          })}
        </RowList>
      ) : (
        !adding && (
          <p className="text-sm text-muted-foreground">None yet.{canWrite && " Use Add to start collecting from one."}</p>
        )
      )}
    </CollapsibleRow>
  )
}

/** What a source reports about itself: where it is, since when, the last success and error. */
function SourceDetails({
  source: s,
  kind,
  now,
  canWrite,
}: {
  source: DataSource
  kind: SourceKind
  now: number
  /** May change it: the diagnosis then offers its fixes. */
  canWrite: boolean
}) {
  const h = s.health
  const queryClient = useQueryClient()
  const off = useSaveMutation({
    mutationFn: () => updateSource(s.id, { kind: s.kind, name: s.name, enabled: false, settings: s.settings }),
    onSuccess: (saved) => refreshSources(queryClient, saved),
  }, { success: `${s.name} is off.`, failed: "Couldn't turn it off" })
  const diagnosis = h.diagnosis
  const fixes: DiagnosisFixes = canWrite
    ? {
        focus: (setting) => {
          const key = fixField(kind.fields, s.settings, setting, diagnosis?.params?.port)
          focusField(`source-${s.id}-${key ?? "name"}`)
        },
        turnOff: { name: s.name, run: () => off.mutate() },
      }
    : {}
  return (
    <div className="flex flex-col gap-2">
      {s.locked && (
        <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <Lock className="size-3.5" />
          Set by <code className="font-mono">FLOWMON_SOURCE_*</code>, so it can't be changed here.
        </span>
      )}
      {s.kind === "snmp" && (
        <Link to={`/snmp/${s.id}`} className="w-fit text-sm underline underline-offset-4">
          Interfaces and health
        </Link>
      )}
      {kind.receivePath && <ReceiveAddress kind={kind} />}
      <dl className="grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[auto_1fr]">
        <dt className="text-muted-foreground">State</dt>
        <dd>
          {statusWords[sourceStatus[h.state]].word} since <TimeAgo iso={h.since} now={now} />
        </dd>
        {h.lastSuccess ? (
          <>
            <dt className="text-muted-foreground">{kind.successLabel ?? "Last success"}</dt>
            <dd>
              <TimeAgo iso={h.lastSuccess} now={now} />
              {h.detail && <span className="text-muted-foreground"> · {h.detail}</span>}
            </dd>
          </>
        ) : (
          kind.successLabel && (
            <>
              <dt className="text-muted-foreground">{kind.successLabel}</dt>
              <dd className="text-muted-foreground">Nothing yet</dd>
            </>
          )
        )}
        {h.lastError && diagnosis && (
          <>
            <dt className="text-muted-foreground">Last error</dt>
            <dd>
              <TimeAgo iso={h.lastError} now={now} />
              {h.state !== "failing" && (
                <>
                  {" · "}
                  <Diagnosis compact diagnosis={diagnosis} className="text-muted-foreground" />
                </>
              )}
            </dd>
          </>
        )}
      </dl>
      {h.state === "failing" && diagnosis && <Diagnosis diagnosis={diagnosis} fixes={fixes} />}
      {h.warnings?.map((w) => (
        <Alert key={w} variant="warning">
          <AlertDescription>{w}</AlertDescription>
        </Alert>
      ))}
    </div>
  )
}

/** Asks, in the question whether to delete a Data Source, whether its log lines go too. */
function AlsoLines({ onChange }: { onChange: (on: boolean) => void }) {
  const [on, setOn] = useState(false)
  return (
    <label className="flex items-center gap-2 py-1 text-foreground">
      <Switch
        checked={on}
        onCheckedChange={(next) => {
          setOn(next)
          onChange(next)
        }}
        aria-label="Also delete its log lines"
      />
      Also delete its log lines
    </label>
  )
}

/** Adds a source of kind, or edits source. Secret fields left empty keep what is stored. */
function SourceForm({
  kind,
  source,
  fill = {},
  draft,
  onSaved,
  onDeleted,
  onIssued,
  onCancel,
}: {
  kind: SourceKind
  source?: DataSource
  /** Values a link filled in for a new source, by field key. */
  fill?: Record<string, string>
  /** Unsaved changes the form begins with. */
  draft?: KindDraft
  /**
   * After saving, while the form is still on the page: what was changed since it was sent, and
   * whether the person is still `here` (not in another field or form).
   */
  onSaved: (saved: DataSource, at: { unsent?: KindDraft; here: boolean }) => void
  onDeleted?: () => void
  /** After adding or rotating made a key, which only this answer has. */
  onIssued: (saved: DataSource) => void
  onCancel?: () => void
}) {
  const queryClient = useQueryClient()
  const id = (k: string) => `source-${source?.id ?? "new"}-${k}`
  const form = useKindForm({ fields: kind.fields, stored: source, fill, draft, defaultName: kind.title, thing: "Data Source", id })
  // A Data Source's secrets go in its settings, where an empty one keeps what is stored.
  const input = (): SourceInput => ({ kind: kind.name, name: form.name, enabled: form.enabled, settings: form.values })
  const root = useRef<HTMLFormElement>(null)
  const save = useSaveMutation({
    mutationFn: (sent: { input: SourceInput; draft: KindDraft }) =>
      source ? updateSource(source.id, sent.input) : createSource(sent.input),
    onSuccess: (next, sent) => {
      refreshSources(queryClient, next)
      void queryClient.invalidateQueries({ queryKey: roots.domains })
      onIssued(next)
      if (!root.current) return
      const unsent = form.unsent(sent.draft, next)
      if (unsent) {
        form.keep(unsent)
        test.reset()
      }
      const at = document.activeElement
      onSaved(next, { unsent, here: !at || at === document.body || root.current.contains(at) })
    },
  }, { success: (_sent, next) => `${next.name} ${source ? "saved" : "added"}.`, failed: "Couldn't save the Data Source" })
  const rotate = useSaveMutation({
    mutationFn: () => rotateSource(source!.id),
    onSuccess: (next) => {
      refreshSources(queryClient, next)
      onIssued(next)
    },
  }, {
    success: (_sent, next) => `New key made for ${next.name}.${next.enabled ? "" : " The source is still off: turn it on to receive again."}`,
    failed: "Couldn't make a new key",
  })
  const remove = useSaveMutation({
    mutationFn: (lines: boolean) => deleteSource(source!.id, lines),
    onSuccess: (deleted) => {
      refreshSources(queryClient)
      if (deleted) void afterLogDelete(queryClient, deleted)
      if (root.current) onDeleted?.()
    },
  }, {
    success: (_lines, deleted) => [`${source?.name} deleted.`, deleted && deletedWords(deleted)].filter(Boolean).join(" "),
    failed: "Couldn't delete the Data Source",
  })
  const confirm = useConfirm()
  const test = useMutation({ mutationFn: () => testSource({ ...input(), id: source?.id }) })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (form.validate()) save.mutate({ input: input(), draft: form.draft })
  }

  return (
    <form ref={root} onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <KindName form={form} />
        <KindFields form={form} />
      </div>
      <KindEnabled form={form}>Collect from it</KindEnabled>
      {test.data && (
        <TestOutcome
          answer={test.data}
          fixes={{
            focus: (setting) =>
              focusField(id((!test.data.ok && fixField(kind.fields, form.values, setting, test.data.diagnosis.params?.port)) || "name")),
          }}
        />
      )}
      {!source && kind.fields.some((f) => f.generated) && (
        <p className="text-sm text-muted-foreground">Flowmon makes the key when you add this, and shows it once.</p>
      )}
      {source && kind.fields.some((f) => f.generated) && (
        <div className="flex flex-wrap items-center gap-3 text-sm">
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={rotate.isPending}
            onClick={async () => {
              const ok = await confirm({
                title: `Make a new key for ${source.name}?`,
                body: <p>The sender stops working until it has the new one. The old key can't be brought back.</p>,
                confirmLabel: "Make new key",
                destructive: true,
              })
              if (ok) rotate.mutate()
            }}
          >
            <RefreshCw />
            Rotate key
          </Button>
          <span className="text-muted-foreground">The key is sealed and can't be shown again.</span>
        </div>
      )}
      <FormError error={test.error ?? save.error ?? remove.error ?? rotate.error} />
      <FormActions>
        {source && (
          <Button
            type="button"
            variant="ghost"
            className="mr-auto text-destructive"
            disabled={remove.isPending}
            onClick={async () => {
              let lines = false
              const ok = await confirm({
                title: `Delete ${source.name}?`,
                body:
                  kind.category === "logs" ? (
                    <>
                      <p>It stops collecting. Its log lines stay until their retention ends, unless you delete them too.</p>
                      <AlsoLines onChange={(on) => (lines = on)} />
                    </>
                  ) : (
                    <p>It stops collecting. What it collected stays until its retention ends. Add it again to collect from it again.</p>
                  ),
                confirmLabel: `Delete ${source.name}`,
                destructive: true,
              })
              if (ok) remove.mutate(lines)
            }}
          >
            <Trash2 />
            Delete
          </Button>
        )}
        <Button type="button" variant="outline" disabled={test.isPending} onClick={() => test.mutate()}>
          {test.isPending ? "Testing…" : "Test"}
        </Button>
        {onCancel && (
          <Button type="button" variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        )}
        <Button type="submit" disabled={save.isPending}>
          {source ? "Save" : "Add"}
        </Button>
      </FormActions>
    </form>
  )
}
