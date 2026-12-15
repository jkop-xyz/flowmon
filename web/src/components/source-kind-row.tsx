import { useMutation, useQueryClient } from "@tanstack/react-query"
import {
  Activity,
  CircleCheck,
  CircleX,
  Database,
  Lock,
  Network,
  Plus,
  RefreshCw,
  ScrollText,
  ShieldCheck,
  SquareTerminal,
  Trash2,
} from "lucide-react"
import { useState, type FormEvent } from "react"
import { Link, useNavigate, useSearchParams } from "react-router"

import { CollapsibleRow, RowHelp, RowList, RowStatus } from "@/components/collapsible-row"
import { Field, FormActions, FormError, TimeAgo } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { IssuedKey, ReceiveAddress } from "@/components/source-receive"
import {
  createSource,
  deleteSource,
  rotateSource,
  testSource,
  updateSource,
  type DataSource,
  type SourceHealth,
  type SourceInput,
  type SourceField,
  type SourceKind,
} from "@/lib/api"
import { useCan } from "@/hooks/use-can"
import {
  kindAnchor,
  kindDocs,
  kindPlural,
  kindSubtitle,
  kindSummary,
  pickedLocation,
  sourceEndpoint,
  sourceNote,
  sourcesKey,
} from "@/lib/sources"
import { cn } from "@/lib/utils"

/** A select's value for "none": Radix selects can't hold an empty string. */
const NONE = "__none__"

const kindIcons: Record<string, typeof Database> = {
  adguard: ShieldCheck,
  snmp: Network,
  syslog: ScrollText,
  journal: SquareTerminal,
  otlp: Activity,
}

const stateLabels: Record<SourceHealth["state"], string> = {
  disabled: "Off",
  starting: "Starting",
  ok: "Collecting",
  failing: "Failing",
}

const stateDot: Record<SourceHealth["state"], string> = {
  disabled: "bg-muted-foreground/40",
  starting: "bg-muted-foreground",
  ok: "bg-emerald-600",
  failing: "bg-destructive",
}

/**
 * The sources of one kind, such as every AdGuard Home, as a row: closed until opened, open by itself while one fails.
 * Each source is a row inside it, and opening one shows its status and settings.
 * ?<kind>=<id> in the URL picks a source (a link from another page); "new" opens the add form.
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
  // A new key remounts the forms, which resets them (Cancel, saving). Closing the row does not.
  const [formKey, setFormKey] = useState(0)
  // A key Flowmon just made is shown once, then forgotten.
  const [issued, setIssued] = useState<{ id: string; name: string; key: string }>()
  const picked = params.get(kind.name)
  const adding = canWrite && picked === "new"
  const pick = (id: string | null) => {
    navigate(pickedLocation(params, kindNames, kind.name, id), { replace: true })
    setFormKey((n) => n + 1)
  }
  // Adding again, with the form already there, keeps what was typed and only brings the row back.
  const add = () => {
    if (!adding) return pick("new")
    navigate(pickedLocation(params, kindNames, kind.name, "new"), { replace: true })
  }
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
      summary={<RowStatus tone={summary.tone}>{summary.text}</RowStatus>}
      action={
        canWrite && (
          <Button size="sm" variant="outline" aria-label={`Add ${kind.title}`} onClick={add}>
            <Plus />
            Add
          </Button>
        )
      }
      attention={summary.tone === "failing"}
      targeted={adding || sources.some((s) => s.id === picked)}
    >
      {docs ? (
        <RowHelp href={docs} external>
          {kind.description}
        </RowHelp>
      ) : (
        <p className="line-clamp-2 max-w-3xl text-sm text-muted-foreground">{kind.description}</p>
      )}
      {adding && (
        <div className="rounded-lg border border-dashed border-ring p-4">
          <p className="mb-3 flex items-center gap-2 text-sm font-medium">
            <Plus className="size-4" />
            New {kind.title}
          </p>
          <SourceForm
            key={`new/${formKey}`}
            kind={kind}
            onDone={(saved) => pick(saved?.id ?? null)}
            onIssued={showIssued}
            onCancel={() => pick(null)}
          />
        </div>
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
                    <span aria-hidden className={cn("size-2 shrink-0 rounded-full", stateDot[s.health.state])} />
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
                summary={
                  <RowStatus tone={note.tone} dot={false}>
                    {note.text}
                  </RowStatus>
                }
                targeted={s.id === picked}
              >
                <SourceDetails source={s} kind={kind} now={now} />
                {issued?.id === s.id && (
                  <IssuedKey name={issued.name} secret={issued.key} kind={kind} onDone={() => setIssued(undefined)} />
                )}
                {canWrite && !s.locked && (
                  <SourceForm
                    key={`${s.id}/${formKey}`}
                    kind={kind}
                    source={s}
                    onDone={(saved) => pick(saved?.id ?? null)}
                    onIssued={showIssued}
                    onCancel={() => setFormKey((n) => n + 1)}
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
function SourceDetails({ source: s, kind, now }: { source: DataSource; kind: SourceKind; now: number }) {
  const h = s.health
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
          {stateLabels[h.state]} since <TimeAgo iso={h.since} now={now} />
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
        {h.lastError && h.error && (
          <>
            <dt className="text-muted-foreground">Last error</dt>
            <dd>
              <TimeAgo iso={h.lastError} now={now} /> · <span className="text-destructive">{h.error}</span>
            </dd>
          </>
        )}
      </dl>
      {h.warnings?.map((w) => (
        <Alert key={w} variant="warning">
          <AlertDescription>{w}</AlertDescription>
        </Alert>
      ))}
    </div>
  )
}

/** Adds a source of kind, or edits source. Secret fields left empty keep what is stored. */
function SourceForm({
  kind,
  source,
  onDone,
  onIssued,
  onCancel,
}: {
  kind: SourceKind
  source?: DataSource
  /** After saving (with what was saved) or deleting. */
  onDone: (saved?: DataSource) => void
  /** After adding or rotating made a key, which only this answer has. */
  onIssued: (saved: DataSource) => void
  onCancel?: () => void
}) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(source?.name ?? kind.title)
  const [enabled, setEnabled] = useState(source?.enabled ?? true)
  const [settings, setSettings] = useState<Record<string, string>>(() => {
    const out: Record<string, string> = {}
    for (const f of kind.fields) out[f.key] = source?.settings[f.key] ?? (f.type === "secret" ? "" : (f.default ?? ""))
    return out
  })
  // A stored secret is kept only while the source still connects to the same place.
  const endpointText = (f: SourceField, v = "") =>
    f.type === "url"
      ? v.trim().replace(/\/+$/, "")
      : f.type === "bool"
        ? String(["true", "1", "yes", "on"].includes((v.trim() || f.default || "").toLowerCase()))
        : v.trim()
  const moved = kind.fields.some(
    (f) => f.endpoint && source && endpointText(f, settings[f.key]) !== endpointText(f, source.settings[f.key]),
  )
  const stored = (f: SourceField) => f.type === "secret" && !!source?.secretsSet.includes(f.key)
  const input = (): SourceInput => ({ kind: kind.name, name, enabled, settings })
  const refresh = () => void queryClient.invalidateQueries({ queryKey: sourcesKey })
  const save = useMutation({
    mutationFn: () => (source ? updateSource(source.id, input()) : createSource(input())),
    onSuccess: (saved) => {
      refresh()
      void queryClient.invalidateQueries({ queryKey: ["domains"] })
      onIssued(saved)
      onDone(saved)
    },
  })
  const rotate = useMutation({
    mutationFn: () => rotateSource(source!.id),
    onSuccess: (saved) => {
      refresh()
      onIssued(saved)
    },
  })
  const remove = useMutation({
    mutationFn: () => deleteSource(source!.id),
    onSuccess: () => {
      refresh()
      onDone()
    },
  })
  const test = useMutation({ mutationFn: () => testSource({ ...input(), id: source?.id }) })
  const id = (k: string) => `source-${source?.id ?? "new"}-${k}`
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id={id("name")} label="Name">
          <Input id={id("name")} value={name} onChange={(e) => setName(e.target.value)} required />
        </Field>
        {kind.fields
          .filter((f) => !f.generated)
          .map((f) =>
            f.type === "select" ? (
              <Field key={f.key} id={id(f.key)} label={f.label} hint={f.help}>
                <Select
                  value={settings[f.key] || NONE}
                  onValueChange={(v) => setSettings({ ...settings, [f.key]: v === NONE ? "" : v })}
                >
                  <SelectTrigger id={id(f.key)} className="w-full">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {(f.options ?? []).map((o) => (
                      <SelectItem key={o || NONE} value={o || NONE}>
                        {o || "None"}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              </Field>
            ) : f.type === "bool" ? (
              <label key={f.key} htmlFor={id(f.key)} className="flex items-center gap-3 self-end text-sm">
                <Switch
                  id={id(f.key)}
                  checked={settings[f.key] === "true"}
                  onCheckedChange={(v) => setSettings({ ...settings, [f.key]: v ? "true" : "false" })}
                />
                <span>
                  {f.label}
                  {f.help && <span className="block text-xs text-muted-foreground">{f.help}</span>}
                </span>
              </label>
            ) : (
              <Field key={f.key} id={id(f.key)} label={f.label} hint={f.help}>
                <Input
                  id={id(f.key)}
                  type={f.type === "secret" ? "password" : f.type === "url" ? "url" : "text"}
                  autoComplete={f.type === "secret" ? "new-password" : "off"}
                  className={f.type === "url" ? "font-mono" : undefined}
                  required={f.required && !(stored(f) && !moved)}
                  placeholder={
                    stored(f)
                      ? moved
                        ? "Enter again for the changed connection"
                        : "Stored; leave empty to keep"
                      : undefined
                  }
                  value={settings[f.key]}
                  onChange={(e) => setSettings({ ...settings, [f.key]: e.target.value })}
                />
              </Field>
            ),
          )}
      </div>
      <label htmlFor={id("enabled")} className="flex items-center gap-3 text-sm">
        <Switch id={id("enabled")} checked={enabled} onCheckedChange={setEnabled} />
        Collect from it
      </label>
      {test.data && (
        <p
          className={
            test.data.ok ? "flex items-center gap-2 text-sm" : "flex items-center gap-2 text-sm text-destructive"
          }
        >
          {test.data.ok ? (
            <CircleCheck className="size-4 shrink-0 text-area" />
          ) : (
            <CircleX className="size-4 shrink-0" />
          )}
          {test.data.message}
        </p>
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
            onClick={() => {
              if (confirm(`Make a new key for ${source.name}? The sender stops working until it has the new one.`))
                rotate.mutate()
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
            onClick={() => {
              if (confirm(`Delete ${source.name}? What it collected stays until its retention ends.`)) remove.mutate()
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
