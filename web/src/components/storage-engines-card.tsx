import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { CircleCheck, CircleX, Lock, Trash2 } from "lucide-react"
import { useState, type FormEvent } from "react"

import { CollapsibleRow } from "@/components/collapsible-row"
import { Diagnosis } from "@/components/diagnosis"
import { Status } from "@/components/status"
import { focusField, type DiagnosisFixes } from "@/lib/diagnosis"
import { AddButton } from "@/components/add-button"
import { ChoiceHint, ChoiceTitle, Field, FormActions, FormError, QueryError, Section, SectionSkeleton } from "@/components/page"
import { choiceNaming } from "@/lib/choice"
import { useConfirm } from "@/hooks/use-confirm"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import {
  addStorageConnection,
  cancelStoreMove,
  deleteOldCopy,
  fetchStatus,
  fetchStorage,
  pauseStoreMove,
  removeStorageConnection,
  resumeStoreMove,
  startStoreMove,
  testStorage,
  type StorageConnection,
  type StorageEngine,
  type StorageTestResult,
  type StoreMove,
} from "@/lib/api"
import { initialValues } from "@/lib/storage"
import { builtinEngine, engineLabel, engineName, engineStores, moveEta, moveProgress } from "@/lib/stores"
import { useSaveMutation } from "@/lib/query-client"

const storageKey = ["storage"]

/**
 * Which engine each store uses, and the connections to external engines. The form is
 * built from what the server says each engine needs, so a new engine needs no code here.
 */
export function StorageEnginesRow() {
  const query = useQuery({
    queryKey: storageKey,
    queryFn: ({ signal }) => fetchStorage(signal),
    // Progress changes by itself while a store moves.
    refetchInterval: (q) => (q.state.data?.stores.some((m) => m.phase === "moving" || m.phase === "paused") ? 2000 : false),
  })
  const status = useQuery({ queryKey: ["status"], queryFn: ({ signal }) => fetchStatus(signal) })
  const [adding, setAdding] = useState(false)
  const stores = engineStores(status.data)
  const moving = !!query.data?.stores.some((m) => m.phase === "moving" || m.phase === "paused")
  return (
    <CollapsibleRow
      id="storage-engines"
      heading="h3"
      title="Storage engines"
      summary={
        moving ? (
          <Status tone="warning" label="A move is running" detail={stores.map((st) => `${st.name}: ${st.engine}`).join(" · ")} />
        ) : (
          stores.length > 0 && <span className="text-sm text-muted-foreground">{stores.map((st) => `${st.name} on ${st.engine}`).join(" · ")}</span>
        )
      }
      attention={moving}
      hint="Connect an external engine here, then move a store to it and back. Connecting doesn't move anything."
    >
      <p className="text-sm text-muted-foreground">The stores keep their data in the built-in DuckDB until one is moved.</p>
      <dl className="grid gap-x-4 gap-y-1 text-sm sm:grid-cols-[auto_1fr]">
        {stores.map((s) => (
          <div key={s.name} className="contents">
            <dt className="text-muted-foreground">{s.name}</dt>
            <dd>{s.engine}</dd>
          </div>
        ))}
      </dl>
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isError ? (
        <QueryError title="Couldn't load the connections" error={query.error} />
      ) : (
        <>
          {query.data.stores.map((m) => (
            <StoreMovePanel key={m.store} move={m} connections={query.data.connections} engines={query.data.engines} />
          ))}
          <Section
            sub
            title="Connections"
            action={!adding && <AddButton noun="connection" onClick={() => setAdding(true)} />}
            className="gap-2"
          >
            {query.data.connections.length === 0 && <p className="text-sm text-muted-foreground">None yet.</p>}
            {query.data.connections.map((c) => (
              <ConnectionRow key={c.id} connection={c} engines={query.data.engines} />
            ))}
            {adding && (
              <Section sub title="Add connection">
                <AddConnection
                  engines={query.data.engines}
                  locked={query.data.connections.filter((c) => c.fromEnv).map((c) => c.engine)}
                  onDone={() => setAdding(false)}
                />
              </Section>
            )}
          </Section>
        </>
      )}
    </CollapsibleRow>
  )
}

/**
 * Where one store can move to, how far a move has got, and the button that deletes the old
 * copy once the store has switched. Nothing is deleted without that press.
 */
function StoreMovePanel({
  move: m,
  connections,
  engines,
}: {
  move: StoreMove
  connections: StorageConnection[]
  engines: StorageEngine[]
}) {
  const queryClient = useQueryClient()
  const labels = Object.fromEntries(engines.map((e) => [e.name, e.label]))
  const name = (id: string) => engineLabel(id, connections, labels)
  const targets = [builtinEngine, ...connections.filter((c) => !c.problem).map((c) => c.id)].filter((id) => id !== m.active)
  const [target, setTarget] = useState("")
  const chosen = targets.includes(target) ? target : (targets.find((id) => id === m.old) ?? targets[0] ?? "")
  const done = () => {
    void queryClient.invalidateQueries({ queryKey: storageKey })
    void queryClient.invalidateQueries({ queryKey: ["status"] })
  }
  const confirm = useConfirm()
  const start = useSaveMutation({
    mutationFn: () => startStoreMove(m.store, chosen),
    onSuccess: done,
  }, { success: `Moving the ${m.label} to ${name(chosen)}.`, failed: `Couldn't start moving the ${m.label}` })
  const pause = useSaveMutation({
    mutationFn: () => pauseStoreMove(m.store),
    onSuccess: done,
  }, { success: `Move of the ${m.label} paused.`, failed: "Couldn't pause the move" })
  const resume = useSaveMutation({
    mutationFn: () => resumeStoreMove(m.store),
    onSuccess: done,
  }, { success: `Move of the ${m.label} resumed.`, failed: "Couldn't resume the move" })
  const cancel = useSaveMutation({
    mutationFn: () => cancelStoreMove(m.store),
    onSuccess: done,
  }, { success: `Move of the ${m.label} cancelled.`, failed: "Couldn't cancel the move" })
  const remove = useSaveMutation({
    mutationFn: () => deleteOldCopy(m.store),
    onSuccess: done,
  }, { success: `Old ${m.label} copy deleted.`, failed: "Couldn't delete the old copy" })
  const moving = m.phase === "moving" || m.phase === "paused"
  const percent = m.daysTotal > 0 ? Math.round((m.daysCopied / m.daysTotal) * 100) : 0
  const eta = moveEta(m)
  return (
    <div className="flex flex-col gap-3 rounded-lg border px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <h3 className="text-sm font-medium">{m.label}</h3>
        <Badge variant="secondary">{moving && m.target ? `Moving to ${name(m.target)}` : name(m.active)}</Badge>
      </div>
      {moving && (
        <>
          <div
            role="progressbar"
            aria-label={`${m.label} move`}
            aria-valuemin={0}
            aria-valuemax={100}
            aria-valuenow={percent}
            className="h-2 overflow-hidden rounded-full bg-muted"
          >
            <div className="h-full bg-primary transition-[width]" style={{ width: `${percent}%` }} />
          </div>
          <p className="text-sm">
            {m.daysTotal === 0 ? "Counting the days…" : moveProgress(m)}
            {m.phase === "paused" ? " · paused" : eta ? ` · ${eta}` : ""}
          </p>
          <p className="text-xs text-muted-foreground">
            New data is written to both engines while this goes on, and reads switch to {m.target ? name(m.target) : "the new engine"}{" "}
            once every day matches.
          </p>
          {m.waiting && <p className="text-sm text-destructive">Waiting: {m.waiting}</p>}
          <div className="flex flex-wrap gap-2">
            {m.phase === "paused" ? (
              <Button size="sm" variant="outline" disabled={resume.isPending} onClick={() => resume.mutate()}>
                Resume
              </Button>
            ) : (
              <Button size="sm" variant="outline" disabled={pause.isPending} onClick={() => pause.mutate()}>
                Pause
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              disabled={cancel.isPending}
              onClick={async () => {
                const ok = await confirm({
                  title: `Cancel moving the ${m.label}?`,
                  body: (
                    <p>
                      It stays on {name(m.active)}. What was copied stays on the new engine until a move to it copies over it. Start the move again to
                      continue.
                    </p>
                  ),
                  confirmLabel: "Cancel move",
                  destructive: true,
                })
                if (ok) cancel.mutate()
              }}
            >
              Cancel move
            </Button>
          </div>
        </>
      )}
      {m.phase === "switched" && m.old && (
        <div className="flex flex-col gap-2">
          <p className="text-sm">
            Moved. The old copy on {name(m.old)} is still there and is no longer written to.
          </p>
          <div>
            <Button
              size="sm"
              variant="outline"
              className="text-destructive"
              disabled={remove.isPending}
              onClick={async () => {
                const ok = await confirm({
                  title: `Delete the old ${m.label} copy?`,
                  body: <p>The copy on {name(m.old ?? "")} is deleted. This can't be undone. The {m.label} on {name(m.active)} is not touched.</p>,
                  confirmLabel: "Delete old copy",
                  destructive: true,
                })
                if (ok) remove.mutate()
              }}
            >
              <Trash2 />
              {remove.isPending ? "Deleting…" : "Delete the old copy"}
            </Button>
          </div>
        </div>
      )}
      {!moving && targets.length > 0 && (
        <div className="flex flex-wrap items-center gap-2">
          <Select value={chosen} onValueChange={setTarget}>
            <SelectTrigger aria-label={`Move the ${m.label} to`} className="w-full sm:w-64">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {targets.map((id) => (
                <SelectItem key={id} value={id}>
                  {name(id)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Button size="sm" disabled={start.isPending || !chosen} onClick={() => start.mutate()}>
            {start.isPending ? "Connecting…" : `Move to ${chosen === builtinEngine ? engineName(builtinEngine) : name(chosen)}`}
          </Button>
        </div>
      )}
      <FormError error={start.error ?? pause.error ?? resume.error ?? cancel.error ?? remove.error} />
    </div>
  )
}

/** A storage test's answer. A failure with an error behind it is a diagnosis; `fixes` point at the form's fields. */
function Outcome({ result, fixes }: { result: StorageTestResult; fixes?: DiagnosisFixes }) {
  const ok = result.outcome === "ok"
  if (result.diagnosis) return <Diagnosis diagnosis={result.diagnosis} cause={result.message} fixes={fixes} />
  return (
    <p className={ok ? "flex items-center gap-2 text-sm" : "flex items-center gap-2 text-sm text-destructive"}>
      {ok ? <CircleCheck className="size-4 shrink-0 text-success" /> : <CircleX className="size-4 shrink-0" />}
      {result.message}
    </p>
  )
}

function ConnectionRow({ connection: c, engines }: { connection: StorageConnection; engines: StorageEngine[] }) {
  const queryClient = useQueryClient()
  const engine = engines.find((e) => e.name === c.engine)
  const test = useMutation({ mutationFn: () => testStorage({ id: c.id, engine: c.engine, values: {} }) })
  const remove = useSaveMutation({
    mutationFn: () => removeStorageConnection(c.id),
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: storageKey }),
  }, { success: `${c.name} removed.`, failed: `Couldn't remove ${c.name}` })
  const confirm = useConfirm()
  const shown = engine?.fields.filter((f) => !f.secret && c.values[f.key] && ["host", "port", "database", "user"].includes(f.key))
  return (
    <div className="flex flex-col gap-2 rounded-lg border px-3 py-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-medium">{c.name}</span>
        <Badge variant="secondary">{engine?.label ?? c.engine}</Badge>
        {c.fromEnv && (
          <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
            <Lock className="size-3.5" />
            Set by <code className="font-mono">FLOWMON_{c.engine.toUpperCase()}_*</code>, so it can't be changed here.
          </span>
        )}
        <span className="ml-auto flex gap-2">
          <Button size="sm" variant="outline" disabled={test.isPending} onClick={() => test.mutate()}>
            {test.isPending ? "Testing…" : "Test"}
          </Button>
          {!c.fromEnv && (
            <Button
              size="sm"
              variant="ghost"
              className="text-destructive"
              disabled={remove.isPending}
              onClick={async () => {
                const ok = await confirm({
                  title: `Remove ${c.name}?`,
                  body: <p>Flowmon forgets how to reach it. Nothing is stored in it that Flowmon deletes. Add it again to use it again.</p>,
                  confirmLabel: `Remove ${c.name}`,
                  destructive: true,
                })
                if (ok) remove.mutate()
              }}
            >
              <Trash2 />
              Remove
            </Button>
          )}
        </span>
      </div>
      <p className="font-mono text-xs text-muted-foreground">
        {shown?.map((f) => `${f.label.toLowerCase()} ${c.values[f.key]}`).join(" · ")}
      </p>
      {c.problem && <p className="text-sm text-destructive">{c.problem}</p>}
      {test.data && <Outcome result={test.data} />}
      <FormError error={test.error ?? remove.error} />
    </div>
  )
}

function AddConnection({
  engines,
  locked,
  onDone,
}: {
  engines: StorageEngine[]
  /** Engines the environment sets, which the page can't add to. */
  locked: string[]
  onDone: () => void
}) {
  const available = engines.filter((e) => !locked.includes(e.name))
  const [engineName, setEngineName] = useState(available[0]?.name ?? "")
  const engine = available.find((e) => e.name === engineName)
  if (!engine) {
    return (
      <p className="text-sm text-muted-foreground">
        Every engine is set by environment variables, so there is nothing to add here.
      </p>
    )
  }
  return (
    <div className="flex flex-col gap-4">
      {available.length > 1 && (
        <Field id="storage-engine" label="Engine">
          <Select value={engineName} onValueChange={setEngineName}>
            <SelectTrigger id="storage-engine" className="w-full sm:w-64">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {available.map((e) => (
                <SelectItem key={e.name} value={e.name}>
                  {e.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
      )}
      <AddForm key={engine.name} engine={engine} onDone={onDone} />
    </div>
  )
}

function AddForm({ engine, onDone }: { engine: StorageEngine; onDone: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(engine.label)
  const [values, setValues] = useState(() => initialValues(engine))
  const save = useSaveMutation({
    mutationFn: () => addStorageConnection({ name, engine: engine.name, values }),
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: storageKey })
      onDone()
    },
  }, { success: `${name.trim()} added.`, failed: "Couldn't add the connection" })
  const test = useMutation({ mutationFn: () => testStorage({ engine: engine.name, values }) })
  const id = (k: string) => `storage-${engine.name}-${k}`
  const required = engine.fields.filter((f) => f.type !== "bool" && f.required)
  const { errors, check, clear } = useFieldErrors<string>({
    name: id("name"),
    ...Object.fromEntries(required.map((f) => [f.key, id(f.key)])),
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = {
      name: missing(name, "Give the connection a name."),
      ...Object.fromEntries(required.map((f) => [f.key, missing(values[f.key] ?? "", `Fill in ${f.label}.`)])),
    }
    if (check(found)) save.mutate()
  }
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
        {engine.fields.map((f) =>
          f.type === "bool" ? (
            <label key={f.key} htmlFor={id(f.key)} className="flex items-center gap-3 self-end text-sm">
              <Switch
                id={id(f.key)}
                checked={values[f.key] === "true"}
                onCheckedChange={(v) => setValues({ ...values, [f.key]: v ? "true" : "false" })}
                {...choiceNaming(id(f.key), !!f.help)}
              />
              <span>
                <ChoiceTitle id={id(f.key)}>{f.label}</ChoiceTitle>
                {f.help && <ChoiceHint id={id(f.key)}>{f.help}</ChoiceHint>}
              </span>
            </label>
          ) : (
            <Field key={f.key} id={id(f.key)} label={f.label} hint={f.help} error={errors[f.key]}>
              <Input
                id={id(f.key)}
                {...invalid(id(f.key), errors[f.key])}
                type={f.secret ? "password" : f.type === "number" ? "number" : "text"}
                autoComplete={f.secret ? "new-password" : "off"}
                value={values[f.key]}
                onChange={(e) => {
                  clear(f.key)
                  setValues({ ...values, [f.key]: e.target.value })
                }}
              />
            </Field>
          ),
        )}
      </div>
      {test.data && (
        <Outcome
          result={test.data}
          fixes={{
            focus: (setting) => {
              // ClickHouse names where it connects "host"; any engine's first secret is its password.
              const key = setting === "credentials" ? engine.fields.find((f) => f.secret)?.key : "host"
              if (key && engine.fields.some((f) => f.key === key)) focusField(id(key))
            },
          }}
        />
      )}
      <FormError error={test.error ?? save.error} />
      <FormActions>
        <Button type="button" variant="outline" disabled={test.isPending} onClick={() => test.mutate()}>
          {test.isPending ? "Testing…" : "Test"}
        </Button>
        <Button type="button" variant="ghost" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" disabled={save.isPending}>
          Add
        </Button>
      </FormActions>
    </form>
  )
}
