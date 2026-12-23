import { useQuery } from "@tanstack/react-query"
import { Lock, Plus, RotateCcw, X } from "lucide-react"
import { useState, type FormEvent, type ReactNode } from "react"

import { CollapsibleRow } from "@/components/collapsible-row"
import { Link } from "@/components/link"
import { Field, FieldError, FormActions, FormError, QueryError, SavedNote, SectionSkeleton, WriteGate } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { useSaveSetting } from "@/hooks/use-save-setting"
import { type Settings } from "@/lib/api"
import { invalid, useFieldErrors } from "@/lib/field-errors"
import { formatBitsPerSecond } from "@/lib/format"
import { settingsQuery } from "@/lib/queries"

function useSettings() {
  return useQuery(settingsQuery())
}

/** A setting's current value on its row's summary, with a lock when an environment variable sets it. */
export function SettingValue({ locked, children }: { locked?: boolean; children: ReactNode }) {
  return (
    <span className="inline-flex max-w-full items-center gap-1.5 text-sm text-muted-foreground">
      {locked && <Lock aria-label="Set by an environment variable" className="size-3.5 shrink-0" />}
      <span className="truncate">{children}</span>
    </span>
  )
}

const plural = (n: number, noun: string) => `${n} ${noun}${n === 1 ? "" : "s"}`

export function EnvLock({ env }: { env: string }) {
  return (
    <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
      <Lock className="size-3.5 shrink-0" />
      <span>
        Set by <code className="font-mono">{env}</code>, so it can't be changed here.
      </span>
    </span>
  )
}

/** Which address ranges are yours: they decide every Flow's Direction. */
export function LocalNetworksRow() {
  const query = useSettings()
  return (
    <CollapsibleRow
      id="local-networks"
      heading="h3"
      title="Local Networks"
      summary={query.data && <SettingValue locked={query.data.localNetworks.locked}>{plural(query.data.localNetworks.value.length, "range")}</SettingValue>}
      hint={
        <>
          <p>
            They decide each Flow's Direction, for Exporters that classify by address and for addresses the interfaces don't
            settle.
          </p>
          <p>
            Changes apply to Flows from now on, and charts mark when. To classify stored Flows again, reprocess an Exporter
            on the{" "}
            <Link to="/sources" className="underline underline-offset-4">
              Sources
            </Link>{" "}
            page.
          </p>
        </>
      }
    >
      <p className="text-sm text-muted-foreground">Addresses in these ranges are Local Hosts; everything else is a Remote IP.</p>
      <RefreshError what="the settings" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the settings" error={query.error} />
      ) : (
        <WriteGate permission="settings:write">
          <LocalNetworksForm key={query.data.localNetworks.value.join(",")} settings={query.data} />
        </WriteGate>
      )}
    </CollapsibleRow>
  )
}

function LocalNetworksForm({ settings }: { settings: Settings }) {
  const { value, defaults, locked, env } = settings.localNetworks
  const [nets, setNets] = useState(value)
  const [adding, setAdding] = useState("")
  const [addError, setAddError] = useState("")
  const save = useSaveSetting("local-networks", { failed: "Couldn't save the Local Networks", show: "local-network-add" })
  const dirty = nets.join(",") !== value.join(",")
  const isDefault = nets.join(",") === defaults.join(",")

  const add = (e: FormEvent) => {
    e.preventDefault()
    const p = adding.trim()
    // The server checks properly; this catches typos before they reach the list.
    if (!/^[0-9a-fA-F:.]+\/\d{1,3}$/.test(p)) {
      setAddError("Enter a prefix such as 192.168.88.0/24 or 2001:db8:1::/48.")
      return
    }
    if (!nets.includes(p)) setNets([...nets, p])
    setAdding("")
    setAddError("")
  }

  return (
    <div className="flex flex-col gap-4">
      <ul className="flex flex-wrap gap-2">
        {nets.map((p) => (
          <li key={p}>
            <Badge variant="outline" className="h-7 gap-1 pr-1 font-mono text-ident">
              {p}
              {defaults.includes(p) && <span className="font-sans text-muted-foreground">default</span>}
              {!locked && (
                <Button
                  size="icon-xs"
                  variant="ghost"
                  className="focus-visible:outline-offset-[-2px]"
                  aria-label={`Remove ${p}`}
                  disabled={nets.length === 1}
                  onClick={() => setNets(nets.filter((n) => n !== p))}
                >
                  <X />
                </Button>
              )}
            </Badge>
          </li>
        ))}
      </ul>
      {locked ? (
        <EnvLock env={env} />
      ) : (
        <>
          <form onSubmit={add} noValidate className="flex flex-col gap-1">
            <div className="flex gap-2">
              <Input
                id="local-network-add"
                {...invalid("local-network-add", addError)}
                value={adding}
                onChange={(e) => setAdding(e.target.value)}
                placeholder="Add a prefix, e.g. 100.64.0.0/10"
                aria-label="Prefix to add"
                className="h-8 w-full font-mono sm:w-72"
              />
              <Button type="submit" size="sm" variant="outline">
                <Plus />
                Add
              </Button>
            </div>
            <FieldError id="local-network-add" error={addError} />
          </form>
          <FormError error={save.error} />
          <FormActions>
            <SavedNote mutationKey={["settings", "local-networks"]} hidden={dirty} />
            {!isDefault && (
              <Button size="sm" variant="ghost" onClick={() => setNets(defaults)}>
                <RotateCcw />
                Defaults
              </Button>
            )}
            {dirty && (
              <Button size="sm" variant="ghost" onClick={() => setNets(value)}>
                Cancel
              </Button>
            )}
            <Button size="sm" disabled={!dirty || save.isPending} onClick={() => save.mutate({ localNetworks: nets })}>
              Save
            </Button>
          </FormActions>
        </>
      )}
    </div>
  )
}

const retentionFields = [
  { key: "raw", label: "Raw Flows", hint: "Every Flow with all its fields: the Flow Explorer and exact Top Remote IPs." },
  { key: "minute", label: "Minute Rollups", hint: "Totals per minute: charts and top lists for ranges under a day." },
  { key: "hour", label: "Hour Rollups", hint: "Totals per hour: charts and top lists for a day or more." },
  { key: "dns", label: "DNS Queries", hint: "Every lookup a DNS Data Source logged, such as AdGuard Home. Kept apart from Flows; the size cap drops them first." },
  { key: "logs", label: "Logs", hint: "Log Lines in the Log Store. Dropped a whole day at a time, in days of UTC." },
] as const

const days = (seconds: number) => Math.round((seconds / 86400) * 100) / 100

/** How long each kind of data is kept. */
export function RetentionRow() {
  const query = useSettings()
  return (
    <CollapsibleRow
      id="retention"
      heading="h3"
      title="Retention"
      summary={query.data && <SettingValue>Raw Flows {days(query.data.retention.raw.seconds)} d · Logs {days(query.data.retention.logs.seconds)} d</SettingValue>}
      hint={
        <>
          <dl className="flex flex-col gap-1.5">
            {retentionFields.map((f) => (
              <div key={f.key}>
                <dt className="font-medium">{f.label}</dt>
                <dd className="text-muted-foreground">{f.hint}</dd>
              </div>
            ))}
          </dl>
          <p>
            Older data is dropped a whole day (or month, for hour Rollups) at a time. Shortening retention drops older data
            at the next cleanup, within ten minutes. Raw Flows take by far the most disk. Logs are kept in the Log Store,
            which has a disk budget of its own.
          </p>
        </>
      }
    >
      <p className="text-sm text-muted-foreground">How long each kind of data is kept.</p>
      <RefreshError what="the settings" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the settings" error={query.error} />
      ) : (
        <WriteGate permission="settings:write">
          <RetentionForm
            key={retentionFields.map((f) => query.data.retention[f.key].seconds).join(",")}
            settings={query.data}
          />
        </WriteGate>
      )}
    </CollapsibleRow>
  )
}

function RetentionForm({ settings }: { settings: Settings }) {
  const initial = Object.fromEntries(retentionFields.map((f) => [f.key, String(days(settings.retention[f.key].seconds))]))
  const [values, setValues] = useState<Record<string, string>>(initial)
  const save = useSaveSetting("retention", { failed: "Couldn't save the retention", show: "retention-raw" })
  const { errors, check, clear } = useFieldErrors<string>(
    Object.fromEntries(retentionFields.map((f) => [f.key, `retention-${f.key}`])),
  )
  const changed = retentionFields.filter((f) => !settings.retention[f.key].locked && values[f.key] !== initial[f.key])
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = Object.fromEntries(
      changed.map((f) => {
        const n = Number(values[f.key])
        const ok = values[f.key].trim() !== "" && n >= settings.minRetentionDays && n <= settings.maxRetentionDays
        return [f.key, !ok && `Keep ${f.label} between ${settings.minRetentionDays} and ${settings.maxRetentionDays} days.`]
      }),
    )
    if (!check(found)) return
    save.mutate({ retentionDays: Object.fromEntries(changed.map((f) => [f.key, Number(values[f.key])])) })
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="grid gap-4 md:grid-cols-3">
        {retentionFields.map((f) => {
          const s = settings.retention[f.key]
          return (
            <Field key={f.key} id={`retention-${f.key}`} label={`${f.label} (days)`} error={errors[f.key]} hint={s.locked ? <EnvLock env={s.env} /> : undefined}>
              <Input
                id={`retention-${f.key}`}
                {...invalid(`retention-${f.key}`, errors[f.key])}
                type="number"
                min={settings.minRetentionDays}
                max={settings.maxRetentionDays}
                step="any"
                value={values[f.key]}
                disabled={s.locked}
                onChange={(e) => {
                  clear(f.key)
                  setValues({ ...values, [f.key]: e.target.value })
                }}
              />
            </Field>
          )
        })}
      </div>
      <FormError error={save.error} />
      <FormActions>
        <SavedNote mutationKey={["settings", "retention"]} hidden={changed.length > 0} />
        {changed.length > 0 && (
          <Button type="button" size="sm" variant="ghost" onClick={() => setValues(initial)}>
            Cancel
          </Button>
        )}
        <Button type="submit" size="sm" disabled={changed.length === 0 || save.isPending}>
          Save
        </Button>
      </FormActions>
    </form>
  )
}

/** How long logs are kept, on the Log Store's own row too. */
export function LogRetentionForm() {
  const settings = useSettings()
  const kept = settings.data && days(settings.data.retention.logs.seconds)
  return (
    settings.data && (
      <WriteGate permission="settings:write">
        <LogRetentionField key={kept} settings={settings.data} kept={kept!} />
      </WriteGate>
    )
  )
}

function LogRetentionField({ settings, kept }: { settings: Settings; kept: number }) {
  const [value, setValue] = useState(String(kept))
  const save = useSaveSetting("log-retention", { failed: "Couldn't save the log retention", show: "log-store-retention" })
  const { errors, check, clear } = useFieldErrors({ days: "log-store-retention" })
  const { locked, env } = settings.retention.logs
  const changed = value !== String(kept)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const n = Number(value)
    const ok = value.trim() !== "" && n >= settings.minRetentionDays && n <= settings.maxRetentionDays
    if (!check({ days: !ok && `Keep logs between ${settings.minRetentionDays} and ${settings.maxRetentionDays} days.` })) return
    save.mutate({ retentionDays: { logs: n } })
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-2">
      <Field id="log-store-retention" label="Keep logs for (days)" error={errors.days} hint={locked ? <EnvLock env={env} /> : undefined}>
        <div className="flex flex-wrap items-center gap-2">
          <Input
            id="log-store-retention"
            {...invalid("log-store-retention", errors.days)}
            type="number"
            min={settings.minRetentionDays}
            max={settings.maxRetentionDays}
            step="any"
            className="w-32"
            value={value}
            disabled={locked}
            onChange={(e) => {
              clear("days")
              setValue(e.target.value)
            }}
          />
          {!locked && (
            <Button type="submit" size="sm" disabled={!changed || save.isPending}>
              Save
            </Button>
          )}
          <SavedNote mutationKey={["settings", "log-retention"]} hidden={changed} />
        </div>
      </Field>
      <FormError error={save.error} />
    </form>
  )
}

/** The internet line's speed, which the Overview measures WAN load against. */
export function InternetLineRow() {
  const query = useSettings()
  return (
    <CollapsibleRow
      id="internet-line"
      heading="h3"
      title="Internet line"
      summary={query.data && <SettingValue>{query.data.line.downBps || query.data.line.upBps ? `${formatBitsPerSecond(query.data.line.downBps)} down · ${formatBitsPerSecond(query.data.line.upBps)} up` : "Not set"}</SettingValue>}
      hint="The Overview shows how full the line is against these, from the router's WAN Interface counters. Empty, it uses the interface's own speed."
    >
      <p className="text-sm text-muted-foreground">Your line's download and upload speed, as your provider sells it.</p>
      <RefreshError what="the settings" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={1} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the settings" error={query.error} />
      ) : (
        <WriteGate permission="settings:write">
          <InternetLineForm key={`${query.data.line.downBps}/${query.data.line.upBps}`} settings={query.data} />
        </WriteGate>
      )}
    </CollapsibleRow>
  )
}

/** Where Flowmon is reached, which notification links are built from. */
export function PublicURLRow() {
  const query = useSettings()
  return (
    <CollapsibleRow
      id="public-url"
      heading="h3"
      title="Public URL"
      summary={query.data && <SettingValue locked={query.data.publicUrl.locked}>{query.data.publicUrl.value || "Not set"}</SettingValue>}
      hint="Notifications link to it, so a tap on a message opens the right page. Empty, messages are sent without links."
    >
      <p className="text-sm text-muted-foreground">The address you open Flowmon at, such as https://flowmon.example.net.</p>
      <RefreshError what="the settings" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={1} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the settings" error={query.error} />
      ) : (
        <WriteGate permission="settings:write">
          <PublicURLForm key={query.data.publicUrl.value} setting={query.data.publicUrl} />
        </WriteGate>
      )}
    </CollapsibleRow>
  )
}

function PublicURLForm({ setting }: { setting: Settings["publicUrl"] }) {
  const [value, setValue] = useState(setting.value)
  const save = useSaveSetting("public-url", { failed: "Couldn't save the Public URL", show: "public-url" })
  const { errors, check, clear } = useFieldErrors({ url: "public-url" })
  const changed = value.trim() !== setting.value
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const text = value.trim()
    if (!check({ url: text !== "" && !/^https?:\/\/[^\s/]+/i.test(text) && "Start with http:// or https://, such as https://flowmon.example.net." })) return
    save.mutate({ publicUrl: value.trim() })
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <Field id="public-url" label="Address" error={errors.url} hint={setting.locked ? <EnvLock env={setting.env} /> : undefined}>
        <Input
          id="public-url"
          {...invalid("public-url", errors.url)}
          type="url"
          className="font-mono"
          placeholder="e.g. https://flowmon.example.net"
          disabled={setting.locked}
          value={value}
          onChange={(e) => {
            clear("url")
            setValue(e.target.value)
          }}
        />
      </Field>
      <FormError error={save.error} />
      {!setting.locked && (
        <FormActions>
          <SavedNote mutationKey={["settings", "public-url"]} hidden={changed} />
          {changed && (
            <Button type="button" size="sm" variant="ghost" onClick={() => setValue(setting.value)}>
              Cancel
            </Button>
          )}
          <Button type="submit" size="sm" disabled={!changed || save.isPending}>
            Save
          </Button>
        </FormActions>
      )}
    </form>
  )
}

/** How long a new install learns what is normal before it sends first-time messages. */
/** The Learning period as a row at the top of the Rules, its summary the number of days. Only settings:write changes it. */
export function LearningPeriodRow() {
  const query = useSettings()
  const days = query.data?.learningDays
  return (
    <CollapsibleRow
      id="learning-period"
      title="Learning period"
      hint="A new Flowmon sees everything for the first time, so for this long after its first Flows, first-time Events (a Device talking to a new ASN Owner, country or Registrable Domain, or receiving on a new Service Port) are recorded in Activity but not sent. A Flowmon that already holds history is past it. 0 sends them at once."
      summary={
        days !== undefined && <span className="text-sm text-muted-foreground">{days === 0 ? "Off" : `${days} ${days === 1 ? "day" : "days"}`}</span>
      }
    >
      <p className="text-sm text-muted-foreground">How long a new Flowmon records first-time Events in Activity without sending them.</p>
      <RefreshError what="the settings" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={1} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the settings" error={query.error} />
      ) : (
        <WriteGate permission="settings:write">
          <LearningPeriodForm key={query.data.learningDays} days={query.data.learningDays} />
        </WriteGate>
      )}
    </CollapsibleRow>
  )
}

function LearningPeriodForm({ days }: { days: number }) {
  const [value, setValue] = useState(String(days))
  const save = useSaveSetting("learning-days", { failed: "Couldn't save the learning period", show: "learning-days" })
  const { errors, check, clear } = useFieldErrors({ days: "learning-days" })
  // Saves as the rest of the Rules tab does: when you leave the field or press Enter.
  const commit = () => {
    if (value.trim() === String(days) || save.isPending) return
    const n = Number(value)
    if (!check({ days: !(value.trim() !== "" && Number.isInteger(n) && n >= 0 && n <= 365) && "Enter a whole number of days from 0 to 365." })) return
    save.mutate({ learningDays: n }, { onError: () => setValue(String(days)) })
  }
  return (
    <form
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        commit()
      }}
      className="flex flex-col gap-2"
    >
      <Field id="learning-days" label="Days" error={errors.days}>
        <Input
          id="learning-days"
          {...invalid("learning-days", errors.days)}
          type="number"
          min={0}
          max={365}
          inputMode="numeric"
          className="max-w-32"
          value={value}
          onBlur={commit}
          onChange={(e) => {
            clear("days")
            setValue(e.target.value)
          }}
        />
      </Field>
      <FormError error={save.error} />
      <SavedNote mutationKey={["settings", "learning-days"]} hidden={value.trim() !== String(days)} />
    </form>
  )
}

const mbps = (bps: number) => (bps > 0 ? String(bps / 1_000_000) : "")

function InternetLineForm({ settings }: { settings: Settings }) {
  const initial = { down: mbps(settings.line.downBps), up: mbps(settings.line.upBps) }
  const [values, setValues] = useState(initial)
  const save = useSaveSetting("line", { failed: "Couldn't save the Internet line", show: "line-down" })
  const { errors, check, clear } = useFieldErrors({ down: "line-down", up: "line-up" })
  const changed = values.down !== initial.down || values.up !== initial.up
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const bad = (v: string) => v.trim() !== "" && !(Number(v) >= 0) && "Enter a speed in Mbit/s, such as 500, or leave it empty."
    if (!check({ down: bad(values.down), up: bad(values.up) })) return
    const bps = (v: string) => Math.round((Number(v) || 0) * 1_000_000)
    save.mutate({ line: { downBps: bps(values.down), upBps: bps(values.up) } })
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="grid gap-4 md:grid-cols-2">
        <Field id="line-down" label="Download (Mbit/s)" error={errors.down}>
          <Input
            id="line-down"
            {...invalid("line-down", errors.down)}
            type="number"
            min={0}
            step="any"
            placeholder="e.g. 500"
            value={values.down}
            onChange={(e) => {
              clear("down")
              setValues({ ...values, down: e.target.value })
            }}
          />
        </Field>
        <Field id="line-up" label="Upload (Mbit/s)" error={errors.up}>
          <Input
            id="line-up"
            {...invalid("line-up", errors.up)}
            type="number"
            min={0}
            step="any"
            placeholder="e.g. 100"
            value={values.up}
            onChange={(e) => {
              clear("up")
              setValues({ ...values, up: e.target.value })
            }}
          />
        </Field>
      </div>
      <FormError error={save.error} />
      <FormActions>
        <SavedNote mutationKey={["settings", "line"]} hidden={changed} />
        {changed && (
          <Button type="button" size="sm" variant="ghost" onClick={() => setValues(initial)}>
            Cancel
          </Button>
        )}
        <Button type="submit" size="sm" disabled={!changed || save.isPending}>
          Save
        </Button>
      </FormActions>
    </form>
  )
}
