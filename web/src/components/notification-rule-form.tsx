import { useMutation, useQuery } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { LogRuleFilter } from "@/components/log-rule-filter"
import { ChannelPicker, CooldownSelect } from "@/components/notification-pickers"
import { Field, FormActions, FormError, TimeAgo } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { GuardedSheet } from "@/components/guarded-sheet"
import { useDraft } from "@/hooks/use-draft"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import {
  createNotificationRule,
  fetchTop,
  previewNotificationRule,
  updateNotificationRule,
  type Channel,
  type NotificationRule,
  type RuleField,
  type RulePreview,
  type RuleTemplate,
} from "@/lib/api"
import { useDeviceLabels } from "@/lib/devices"
import { invalid, useFieldErrors } from "@/lib/field-errors"
import { useSaveMutation } from "@/lib/query-client"
import { fieldShown } from "@/lib/rule-fields"
import { cn } from "@/lib/utils"

function defaults(t: RuleTemplate, given?: Record<string, string>) {
  const out: Record<string, string> = {}
  for (const f of t.params) out[f.key] = given?.[f.key] ?? f.default ?? ""
  return out
}

type DeviceOption = { mac: string; label: string; detail: string }

/** Picks a Device by name: the ones with traffic in the last 30 days, searchable by label, vendor, address or MAC. */
function DevicePicker({ id, value, onChange }: { id: string; value: string; onChange: (mac: string) => void }) {
  const labels = useDeviceLabels()
  const [query, setQuery] = useState("")
  const top = useQuery({
    queryKey: ["rule-form-devices"],
    queryFn: ({ signal }) => fetchTop("devices", { from: new Date(Date.now() - 30 * 24 * 3600_000), to: new Date() }, signal, 200),
    staleTime: 60_000,
  })
  const options: DeviceOption[] = (top.data?.result.items ?? [])
    .filter((i) => i.mac)
    .map((i) => ({
      mac: i.mac!,
      label: labels[i.mac!] ?? i.vendor ?? i.mac!,
      detail: [i.host, i.vendor && labels[i.mac!] ? i.vendor : "", i.mac].filter(Boolean).join(" · "),
    }))
  const chosen = options.find((o) => o.mac === value)
  const q = query.trim().toLowerCase()
  const matches = q ? options.filter((o) => `${o.label} ${o.detail}`.toLowerCase().includes(q)).slice(0, 6) : []
  if (value) {
    return (
      <div className="flex items-center justify-between gap-2 rounded-lg border px-2.5 py-1 text-sm">
        <span className="min-w-0 truncate">
          {chosen?.label ?? value} <span className="text-muted-foreground">{chosen ? chosen.mac : ""}</span>
        </span>
        <Button type="button" size="sm" variant="ghost" onClick={() => onChange("")}>
          Change
        </Button>
      </div>
    )
  }
  return (
    <div className="flex flex-col gap-1">
      <Input
        id={id}
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        placeholder="Search by name, vendor, address or MAC"
        autoComplete="off"
      />
      {q && matches.length === 0 && <p className="text-xs text-muted-foreground">No Device in the last 30 days matches.</p>}
      {matches.length > 0 && (
        <ul className="flex flex-col overflow-hidden rounded-lg border">
          {matches.map((o) => (
            <li key={o.mac}>
              <button type="button" className="flex w-full flex-col items-start px-2.5 py-1.5 text-left text-sm hover:bg-muted" onClick={() => onChange(o.mac)}>
                <span>{o.label}</span>
                <span className="text-xs text-muted-foreground">{o.detail}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

/** What is wrong with a number field's text, or nothing. */
function numberProblem(f: RuleField, text: string): string | undefined {
  if (f.type !== "number" && f.type !== "decimal") return undefined
  const n = Number(text)
  if (!text.trim() || Number.isNaN(n)) return `Enter a number for ${f.label}.`
  if (f.type === "number" && (!Number.isInteger(n) || n < 1)) return `${f.label} is a whole number, 1 or more.`
  if (f.type === "decimal" && n < 0) return `${f.label} can't be less than 0.`
  return undefined
}

function ParamInput({ f, id, value, onChange, error }: { f: RuleField; id: string; value: string; onChange: (v: string) => void; error?: string }) {
  switch (f.type) {
    case "select":
      return (
        <Select value={value} onValueChange={onChange}>
          <SelectTrigger id={id} className="w-full">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            {(f.options ?? []).map((o) => (
              <SelectItem key={o.value} value={o.value}>
                {o.label}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )
    case "logfilter":
      return <LogRuleFilter id={id} value={value} onChange={onChange} />
    case "device":
      return <DevicePicker id={id} value={value} onChange={onChange} />
    case "number":
    case "decimal":
      return (
        <Input
          id={id}
          type="number"
          inputMode={f.type === "number" ? "numeric" : "decimal"}
          min={f.type === "number" ? 1 : 0}
          step={f.type === "number" ? 1 : "any"}
          value={value}
          placeholder={f.placeholder}
          onChange={(e) => onChange(e.target.value)}
          {...invalid(id, error)}
        />
      )
  }
  return <Input id={id} value={value} placeholder={f.placeholder} autoComplete="off" onChange={(e) => onChange(e.target.value)} {...invalid(id, error)} />
}

/** How a Rule looked over the last 7 days. */
function PreviewResult({ preview, now }: { preview: RulePreview; now: number }) {
  const { sent, held, fires } = preview
  return (
    <div className="flex flex-col gap-2 rounded-lg border bg-muted/40 p-3 text-sm" data-testid="rule-preview">
      <p className="font-medium">
        Over the last 7 days it would have sent {sent} {sent === 1 ? "message" : "messages"}
        {held > 0 && `, and held back ${held} more with its cooldown`}.
      </p>
      {!preview.dataSince && <p className="text-muted-foreground">There is no data in that range, so this says nothing yet.</p>}
      {preview.dataSince && (
        <p className="text-xs text-muted-foreground">
          Data goes back to <TimeAgo iso={preview.dataSince} now={now} />.
        </p>
      )}
      {fires.length > 0 && (
        <ul className="flex flex-col gap-1">
          {fires.map((f, i) => (
            <li key={i} className={cn("flex flex-wrap justify-between gap-x-3", f.held && "text-muted-foreground")}>
              <span className="min-w-0 break-words">
                {f.subject}: {f.measured}
                {f.held && " (held back)"}
              </span>
              <TimeAgo iso={f.time} now={now} />
            </li>
          ))}
        </ul>
      )}
      {sent + held > fires.length && <p className="text-xs text-muted-foreground">Showing the latest {fires.length}.</p>}
    </div>
  )
}

/** Makes a Rule from a Rule Template, or edits one: its sentence as a form, with a preview over the last 7 days. */
export function RuleSheet({
  templates,
  channels,
  rule,
  open,
  onClose,
  onSaved,
}: {
  templates: RuleTemplate[]
  channels: Channel[]
  rule?: NotificationRule
  open: boolean
  onClose: () => void
  /** Gets the Rule as saved. */
  onSaved: (rule: NotificationRule) => void
}) {
  const [templateId, setTemplateId] = useState(rule?.template ?? templates[0]?.id ?? "")
  // A built-in Rule with settings is edited from its own fields; the others are made from the list.
  const template = rule?.builtin ? { id: rule.template, name: rule.name, sentence: rule.sentence, params: rule.params } : templates.find((t) => t.id === templateId)
  return (
    <GuardedSheet thing="Rule" open={open} onClose={onClose}>
      <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-md">
        <SheetHeader>
          <SheetTitle>{rule ? "Edit Rule" : "Add Rule"}</SheetTitle>
          <SheetDescription>{rule ? rule.sentence : "Pick a Rule Template, then fill in its sentence."}</SheetDescription>
        </SheetHeader>
        {template && (
          <RuleForm
            // A new form for each template, so one template's values never leak into another's.
            key={template.id}
            templates={templates}
            template={template}
            onTemplate={setTemplateId}
            channels={channels}
            rule={rule}
            onClose={onClose}
            onSaved={onSaved}
          />
        )}
      </SheetContent>
    </GuardedSheet>
  )
}

function RuleForm({
  templates,
  template,
  onTemplate,
  channels,
  rule,
  onClose,
  onSaved,
}: {
  templates: RuleTemplate[]
  template: RuleTemplate
  onTemplate: (id: string) => void
  channels: Channel[]
  rule?: NotificationRule
  onClose: () => void
  onSaved: (rule: NotificationRule) => void
}) {
  const [values, setValues] = useState(() => defaults(template, rule?.values))
  const [recipients, setRecipients] = useState<string[]>(rule?.recipients ?? channels.filter((c) => c.enabled).map((c) => c.id))
  const [cooldown, setCooldown] = useState(rule?.cooldownSeconds ?? 3600)
  const [previewedAt, setPreviewedAt] = useState(0)
  const id = (k: string) => `rule-${rule?.id ?? "new"}-${k}`
  const params = () => {
    const out: Record<string, string> = {}
    for (const f of template.params) if (fieldShown(f, template.params, values)) out[f.key] = values[f.key] ?? ""
    return out
  }
  // A new Rule's row opens, comes into view with focus and is marked, which says it was added; a toast
  // would cover that row on a phone.
  const save = useSaveMutation({
    mutationFn: () =>
      rule
        ? updateNotificationRule(rule.id, { params: params(), recipients, cooldownSeconds: cooldown })
        : createNotificationRule({ template: template.id, params: params(), recipients, cooldownSeconds: cooldown }),
    onSuccess: (saved) => {
      onSaved(saved)
      onClose()
    },
  }, { success: rule ? `${rule.name} saved.` : null, failed: "Couldn't save the Rule" })
  const cancel = useDraft({ values, recipients, cooldown })
  const { errors, check, clear } = useFieldErrors<string>(Object.fromEntries(template.params.map((f) => [f.key, id(f.key)])))
  const preview = useMutation({
    mutationFn: () => previewNotificationRule({ template: template.id, params: params(), cooldownSeconds: cooldown }),
    onMutate: () => setPreviewedAt(Date.now()),
  })
  // Changing anything makes an earlier preview stale.
  const set = (k: string, v: string) => {
    preview.reset()
    clear(k)
    setValues({ ...values, [k]: v })
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = Object.fromEntries(
      template.params.filter((f) => fieldShown(f, template.params, values)).map((f) => [f.key, numberProblem(f, values[f.key] ?? "")]),
    )
    if (check(found)) save.mutate()
  }
  const shown = template.params.filter((f) => fieldShown(f, template.params, values))
  const isUnit = (f: RuleField) => f.type === "select" && f.key.endsWith("unit")

  return (
    <form onSubmit={submit} noValidate className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
        {!rule && (
          <Field id={id("template")} label="Rule Template" hint={template.sentence}>
            <Select value={template.id} onValueChange={onTemplate}>
              <SelectTrigger id={id("template")} className="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {templates.map((t) => (
                  <SelectItem key={t.id} value={t.id}>
                    {t.name}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </Field>
        )}
        {shown.map((f, i) => {
          if (isUnit(f)) return null // shown beside the number before it
          const unit = shown[i + 1] && isUnit(shown[i + 1]) ? shown[i + 1] : undefined
          return (
            <Field key={f.key} id={id(f.key)} label={f.label} hint={f.help} error={errors[f.key]}>
              {unit ? (
                <div className="grid grid-cols-[1fr_auto] gap-2">
                  <ParamInput f={f} id={id(f.key)} value={values[f.key] ?? ""} onChange={(v) => set(f.key, v)} error={errors[f.key]} />
                  <div className="w-28">
                    <ParamInput f={unit} id={id(unit.key)} value={values[unit.key] ?? ""} onChange={(v) => set(unit.key, v)} />
                  </div>
                </div>
              ) : (
                <ParamInput f={f} id={id(f.key)} value={values[f.key] ?? ""} onChange={(v) => set(f.key, v)} error={errors[f.key]} />
              )}
            </Field>
          )
        })}
        <ChannelPicker id={id("channels")} channels={channels} chosen={recipients} onChange={setRecipients} logs={template.params.some((p) => p.type === "logfilter")} />
        <div className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
          <span className="font-medium" id={id("cooldown")}>
            Cooldown
          </span>
          <CooldownSelect id={id("cooldown")} value={cooldown} onChange={(s) => (preview.reset(), setCooldown(s))} />
          <span className="basis-full text-muted-foreground">
            After it tells you, it stays quiet until the value is back under the limit and the cooldown is over, whichever is later.
          </span>
        </div>
        {preview.data && <PreviewResult preview={preview.data} now={previewedAt} />}
        {preview.isError && (
          <Alert variant="destructive">
            <AlertDescription>{preview.error.message}</AlertDescription>
          </Alert>
        )}
        <FormError error={save.error} />
      </div>
      <div className="border-t p-4">
        <FormActions>
          <Button type="button" variant="ghost" onClick={cancel}>
            Cancel
          </Button>
          <Button type="button" variant="outline" disabled={preview.isPending} onClick={() => preview.mutate()}>
            {preview.isPending ? "Checking…" : "Preview"}
          </Button>
          <Button type="submit" disabled={save.isPending}>
            {rule ? "Save" : "Add Rule"}
          </Button>
        </FormActions>
      </div>
    </form>
  )
}
