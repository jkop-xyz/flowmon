import type { ReactNode } from "react"

import { ChoiceHint, ChoiceTitle, Field } from "@/components/page"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import { useRowTitle } from "@/hooks/use-row-title"
import { docsLink } from "@/lib/sources"
import { choiceNaming } from "@/lib/choice"
import { invalid } from "@/lib/field-errors"
import type { KindField, KindForm } from "@/lib/kind-form"

/** A select's value for "none": Radix selects can't hold an empty string. */
const NONE = "__none__"

/** The name field. */
export function KindName({ form, maxLength }: { form: KindForm; maxLength?: number }) {
  const id = form.id("name")
  return (
    <Field id={id} label="Name" error={form.errors.name}>
      <Input
        id={id}
        {...invalid(id, form.errors.name)}
        value={form.name}
        maxLength={maxLength}
        onChange={(e) => form.setName(e.target.value)}
      />
    </Field>
  )
}

/** The switch that turns the thing on, read with the row's title when it sits in a row. */
export function KindEnabled({ form, children }: { form: KindForm; children: ReactNode }) {
  const row = useRowTitle()
  const id = form.id("enabled")
  return (
    <label htmlFor={id} className="flex items-center gap-3 text-sm">
      <Switch
        id={id}
        checked={form.enabled}
        onCheckedChange={form.setEnabled}
        aria-labelledby={row ? `${row} ${id}-title` : undefined}
      />
      <span id={`${id}-title`}>{children}</span>
    </label>
  )
}

/**
 * The kind's fields, drawn from their types. A switch that turns fields on sits beside them. With
 * `clearable`, a stored secret can be removed.
 */
export function KindFields({ form, clearable = false }: { form: KindForm; clearable?: boolean }) {
  const row = useRowTitle()
  const { id, values, set, errors } = form
  const shown = form.fields.filter((f) => !f.generated)
  const hint = (f: KindField) =>
    f.docs ? (
      <>
        {f.help}{" "}
        <a
          href={docsLink(f.docs)}
          target="_blank"
          rel="noreferrer"
          className="underline underline-offset-2 hover:text-foreground"
        >
          Read more
        </a>
      </>
    ) : (
      f.help
    )
  const toggle = (f: KindField) => (
    <Switch
      id={id(f.key)}
      checked={values[f.key] === "true"}
      onCheckedChange={(v) => set(f.key, v ? "true" : "false")}
      disabled={form.off(f)}
      {...choiceNaming(id(f.key), !!f.help, row)}
    />
  )
  const control = (f: KindField) => {
    const off = form.off(f)
    if (f.type === "select") {
      return (
        <Field key={f.key} id={id(f.key)} label={f.label} hint={hint(f)}>
          <Select value={values[f.key] || NONE} onValueChange={(v) => set(f.key, v === NONE ? "" : v)} disabled={off}>
            <SelectTrigger id={id(f.key)} className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {(f.options ?? []).map((o) => {
                const { value, label } = typeof o === "string" ? { value: o, label: o || "None" } : o
                return (
                  <SelectItem key={value || NONE} value={value || NONE}>
                    {label}
                  </SelectItem>
                )
              })}
            </SelectContent>
          </Select>
        </Field>
      )
    }
    if (f.type === "bool") {
      return (
        <label key={f.key} htmlFor={id(f.key)} className="flex items-center gap-3 self-end text-sm">
          {toggle(f)}
          <span>
            <ChoiceTitle id={id(f.key)}>{f.label}</ChoiceTitle>
            {f.help && <ChoiceHint id={id(f.key)}>{f.help}</ChoiceHint>}
          </span>
        </label>
      )
    }
    const common = {
      id: id(f.key),
      ...invalid(id(f.key), errors[f.key]),
      value: values[f.key] ?? "",
      onChange: (e: { target: { value: string } }) => set(f.key, e.target.value),
    }
    if (f.type === "secret") {
      const cleared = form.cleared.includes(f.key)
      const placeholder = cleared
        ? "Will be removed when you save"
        : form.isStored(f)
          ? form.moved
            ? "Enter again for the changed connection"
            : "Stored; leave empty to keep"
          : f.placeholder
      const props = { ...common, placeholder, autoComplete: "new-password", disabled: off || cleared }
      return (
        <Field
          key={f.key}
          id={id(f.key)}
          label={f.label}
          error={errors[f.key]}
          hint={
            <>
              {hint(f)}
              {clearable && form.isStored(f) && (
                <>
                  {f.help && " "}
                  <button
                    type="button"
                    className="underline underline-offset-4"
                    onClick={() => form.toggleCleared(f.key)}
                  >
                    {cleared ? "Keep it" : "Remove it"}
                  </button>
                </>
              )}
            </>
          }
        >
          {f.multiline ? (
            <Textarea {...props} rows={3} className="font-mono" spellCheck={false} />
          ) : (
            <Input {...props} type="password" />
          )}
        </Field>
      )
    }
    return (
      <Field key={f.key} id={id(f.key)} label={f.label} hint={hint(f)} error={errors[f.key]}>
        {f.type === "list" ? (
          <Textarea {...common} placeholder={f.placeholder} rows={2} spellCheck={false} />
        ) : (
          <Input
            {...common}
            placeholder={f.placeholder}
            autoComplete="off"
            disabled={off}
            type={f.type === "url" ? "url" : "text"}
            inputMode={f.type === "number" ? "numeric" : undefined}
            pattern={f.type === "number" ? "[0-9]*" : undefined}
            className={f.type === "url" ? "font-mono" : undefined}
          />
        )}
      </Field>
    )
  }
  return shown
    .filter((f) => !f.enabledBy)
    .map((f) => {
      const parts = shown.filter((d) => d.enabledBy === f.key)
      if (parts.length === 0) return control(f)
      // A switch and the fields it turns on, side by side: "Listen on UDP" beside its port. An
      // unseen label above the switch puts it level with the field's input, its hint under it.
      return (
        <div
          key={f.key}
          role="group"
          aria-labelledby={`${id(f.key)}-title`}
          className="grid gap-4 sm:col-span-2 sm:grid-cols-2"
        >
          <div className="flex flex-col gap-2">
            <Label aria-hidden className="invisible max-sm:hidden">
              {f.label}
            </Label>
            <label htmlFor={id(f.key)} className="flex min-h-8 items-center gap-3 text-sm">
              {toggle(f)}
              <ChoiceTitle id={id(f.key)}>{f.label}</ChoiceTitle>
            </label>
            {f.help && <ChoiceHint id={id(f.key)}>{f.help}</ChoiceHint>}
          </div>
          {parts.map(control)}
        </div>
      )
    })
}
