import { useMutation, useQueryClient } from "@tanstack/react-query"
import { Activity, CircleCheck, Database, Lock, Network, RefreshCw, ScrollText, ShieldCheck, SquareTerminal, Trash2 } from "lucide-react"
import { useState, type FormEvent } from "react"
import { Link, useNavigate, useSearchParams } from "react-router"

import { AddButton } from "@/components/add-button"
import { CollapsibleRow, RowHelp, RowList } from "@/components/collapsible-row"
import { Diagnosis } from "@/components/diagnosis"
import { diagnosisOf, focusField, type DiagnosisFixes, type FixSetting } from "@/lib/diagnosis"
import { ChoiceHint, ChoiceTitle, Field, FormActions, FormError, Section, TimeAgo } from "@/components/page"
import { choiceNaming } from "@/lib/choice"
import { NamedStatus, Status } from "@/components/status"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { useRowTitle } from "@/hooks/use-row-title"
import { Label } from "@/components/ui/label"
import { Switch } from "@/components/ui/switch"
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
  type SourceField,
  type SourceKind,
} from "@/lib/api"
import { useCan } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { sourceStatus, statusWords } from "@/lib/status"
import { useSaveMutation } from "@/lib/query-client"
import {
  kindAnchor,
  docsLink,
  fillsOf,
  kindDocs,
  kindPlural,
  kindSubtitle,
  kindSummary,
  pickedLocation,
  sourceEndpoint,
  sourceNote,
  sourcesKey,
} from "@/lib/sources"

/** A select's value for "none": Radix selects can't hold an empty string. */
const NONE = "__none__"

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
      summary={<Status tone={summary.tone} label={summary.text} />}
      action={
        canWrite && (
          <AddButton short noun={kind.title} onClick={add} />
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
            key={`new/${formKey}`}
            kind={kind}
            fill={fillsOf(params)}
            onDone={(saved) => pick(saved?.id ?? null)}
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

/**
 * The id of the form field a fix focuses: the port that clashes, where the source connects, or
 * its first secret. undefined when the kind has no such field.
 */
function fixField(kind: SourceKind, settings: Record<string, string>, setting: FixSetting, port?: string) {
  const fields = kind.fields.filter((f) => !f.generated)
  const value = (key: string) => settings[key] || fields.find((f) => f.key === key)?.default
  switch (setting) {
    case "port":
      return fields.find((f) => f.key.endsWith("_port") && value(f.key) === port)?.key
    case "address":
      return fields.find((f) => f.endpoint && (f.type === "url" || f.type === "text"))?.key
    case "credentials":
      return fields.find((f) => f.type === "secret")?.key
  }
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
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: sourcesKey }),
  }, { success: `${s.name} is off.`, failed: "Couldn't turn it off" })
  const diagnosis = diagnosisOf(h)
  const fixes: DiagnosisFixes = canWrite
    ? {
        focus: (setting) => {
          const key = fixField(kind, s.settings, setting, diagnosis?.params?.port)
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

/** Adds a source of kind, or edits source. Secret fields left empty keep what is stored. */
function SourceForm({
  kind,
  source,
  fill = {},
  onDone,
  onIssued,
  onCancel,
}: {
  kind: SourceKind
  source?: DataSource
  /** Values a link filled in for a new source, by field key. */
  fill?: Record<string, string>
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
    for (const f of kind.fields) out[f.key] = source?.settings[f.key] ?? (f.type === "secret" ? "" : (fill[f.key] ?? f.default ?? ""))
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
  const save = useSaveMutation({
    mutationFn: () => (source ? updateSource(source.id, input()) : createSource(input())),
    onSuccess: (next) => {
      refresh()
      void queryClient.invalidateQueries({ queryKey: ["domains"] })
      onIssued(next)
      onDone(next)
    },
  }, { success: source ? `${name.trim()} saved.` : `${name.trim()} added.`, failed: "Couldn't save the Data Source" })
  const rotate = useSaveMutation({
    mutationFn: () => rotateSource(source!.id),
    onSuccess: (next) => {
      refresh()
      onIssued(next)
    },
  }, { success: `New key made for ${source?.name}.`, failed: "Couldn't make a new key" })
  const remove = useSaveMutation({
    mutationFn: () => deleteSource(source!.id),
    onSuccess: () => {
      refresh()
      onDone()
    },
  }, { success: `${source?.name} deleted.`, failed: "Couldn't delete the Data Source" })
  const confirm = useConfirm()
  const id = (k: string) => `source-${source?.id ?? "new"}-${k}`
  const row = useRowTitle()
  const off = (f: SourceField) => !!f.enabledBy && settings[f.enabledBy] !== "true"
  const required = kind.fields.filter(
    (f) => !f.generated && f.type !== "select" && f.type !== "bool" && f.required && !(stored(f) && !moved) && !off(f),
  )
  const { errors, check, clear } = useFieldErrors<string>({
    name: id("name"),
    ...Object.fromEntries(required.map((f) => [f.key, id(f.key)])),
  })
  const test = useMutation({ mutationFn: () => testSource({ ...input(), id: source?.id }) })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = {
      name: missing(name, "Give the Data Source a name."),
      ...Object.fromEntries(required.map((f) => [f.key, missing(settings[f.key] ?? "", `Fill in ${f.label}.`)])),
    }
    if (check(found)) save.mutate()
  }

  const shown = kind.fields.filter((f) => !f.generated)
  const hint = (f: SourceField) =>
    f.docs ? (
      <>
        {f.help}{" "}
        <a href={docsLink(f.docs)} target="_blank" rel="noreferrer" className="underline underline-offset-2 hover:text-foreground">
          Read more
        </a>
      </>
    ) : (
      f.help
    )
  /** One field's control; off is set while the switch that turns the field on is off. */
  const control = (f: SourceField, off = false) =>
    f.type === "select" ? (
      <Field key={f.key} id={id(f.key)} label={f.label} hint={hint(f)}>
        <Select
          value={settings[f.key] || NONE}
          onValueChange={(v) => setSettings({ ...settings, [f.key]: v === NONE ? "" : v })}
          disabled={off}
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
          disabled={off}
          {...choiceNaming(id(f.key), !!f.help, row)}
        />
        <span>
          <ChoiceTitle id={id(f.key)}>{f.label}</ChoiceTitle>
          {f.help && <ChoiceHint id={id(f.key)}>{f.help}</ChoiceHint>}
        </span>
      </label>
    ) : (
      <Field key={f.key} id={id(f.key)} label={f.label} hint={hint(f)} error={errors[f.key]}>
        <Input
          id={id(f.key)}
          {...invalid(id(f.key), errors[f.key])}
          type={f.type === "secret" ? "password" : f.type === "url" ? "url" : "text"}
          autoComplete={f.type === "secret" ? "new-password" : "off"}
          className={f.type === "url" ? "font-mono" : undefined}
          disabled={off}
          placeholder={
            stored(f)
              ? moved
                ? "Enter again for the changed connection"
                : "Stored; leave empty to keep"
              : undefined
          }
          value={settings[f.key]}
          onChange={(e) => {
            clear(f.key)
            setSettings({ ...settings, [f.key]: e.target.value })
          }}
        />
      </Field>
    )

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id={id("name")} label="Name" error={errors.name}>
          <Input
            id={id("name")}
            {...invalid(id("name"), errors.name)}
            value={name}
            onChange={(e) => {
              clear("name")
              setName(e.target.value)
            }}
          />
        </Field>
        {shown
          .filter((f) => !f.enabledBy)
          .map((f) => {
            const parts = shown.filter((d) => d.enabledBy === f.key)
            if (parts.length === 0) return control(f)
            // A switch and the fields it turns on, side by side: "Listen on UDP" beside its port. An
            // unseen label above the switch puts it level with the field's input, its hint under it.
            return (
              <div key={f.key} role="group" aria-labelledby={`${id(f.key)}-title`} className="grid gap-4 sm:col-span-2 sm:grid-cols-2">
                <div className="flex flex-col gap-2">
                  <Label aria-hidden className="invisible max-sm:hidden">
                    {f.label}
                  </Label>
                  <label htmlFor={id(f.key)} className="flex min-h-8 items-center gap-3 text-sm">
                    <Switch
                      id={id(f.key)}
                      checked={settings[f.key] === "true"}
                      onCheckedChange={(v) => setSettings({ ...settings, [f.key]: v ? "true" : "false" })}
                      {...choiceNaming(id(f.key), !!f.help, row)}
                    />
                    <ChoiceTitle id={id(f.key)}>{f.label}</ChoiceTitle>
                  </label>
                  {f.help && <ChoiceHint id={id(f.key)}>{f.help}</ChoiceHint>}
                </div>
                {parts.map((d) => control(d, off(d)))}
              </div>
            )
          })}
      </div>
      <label htmlFor={id("enabled")} className="flex items-center gap-3 text-sm">
        <Switch
          id={id("enabled")}
          checked={enabled}
          onCheckedChange={setEnabled}
          aria-labelledby={row ? `${row} ${id("enabled")}-title` : undefined}
        />
        <span id={`${id("enabled")}-title`}>Collect from it</span>
      </label>
      {test.data?.ok && (
        <p className="flex items-center gap-2 text-sm">
          <CircleCheck className="size-4 shrink-0 text-success" />
          {test.data.message}
        </p>
      )}
      {test.data && !test.data.ok && (
        <Diagnosis
          diagnosis={diagnosisOf(test.data)!}
          fixes={{
            focus: (setting) => focusField(id(fixField(kind, settings, setting, test.data.diagnosis?.params?.port) ?? "name")),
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
              const ok = await confirm({
                title: `Delete ${source.name}?`,
                body: <p>It stops collecting. What it collected stays until its retention ends. Add it again to collect from it again.</p>,
                confirmLabel: `Delete ${source.name}`,
                destructive: true,
              })
              if (ok) remove.mutate()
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
