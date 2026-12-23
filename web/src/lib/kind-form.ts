import { useState } from "react"

import type { FixSetting } from "@/lib/diagnosis"
import { changed, choose, leftAfter, shown, typeText, type Edits } from "@/lib/edits"
import { missing, useFieldErrors } from "@/lib/field-errors"

/** One setting of a kind of Data Source or Channel; the form is drawn from these. */
export type KindField = {
  key: string
  label: string
  type: string
  required?: boolean
  default?: string
  help?: string
  /** Where it connects. Changing it means entering the secrets again. */
  endpoint?: boolean
  /** A select's choices; "" means none. */
  options?: readonly (string | { value: string; label: string })[]
  placeholder?: string
  multiline?: boolean
  /** A secret Flowmon makes: not in the form. */
  generated?: boolean
  /** The switch that turns this field on: drawn beside it, and disabled while it is off. */
  enabledBy?: string
  /** The section of the docs that says more, as a path under docs/. */
  docs?: string
}

/** What is stored of the thing the form edits: secrets are only named in `secretsSet`. */
type Stored = { name: string; enabled: boolean; settings: Record<string, string>; secretsSet: string[] }

/**
 * Everything the person changed in the form and hasn't saved: values by field key, with the name
 * under "name" and the switch under "enabled", and the stored secrets to remove.
 */
export type KindDraft = { edits: Edits<string>; cleared: string[] }

/** A field's value as it decides where the thing connects, so "https://a/" and "https://a" are one place. */
function endpointText(f: KindField, v = "") {
  if (f.type === "url") return v.trim().replace(/\/+$/, "")
  if (f.type === "bool") return String(["true", "1", "yes", "on"].includes((v.trim() || f.default || "").toLowerCase()))
  return v.trim()
}

/**
 * The state of a form for one kind of thing: its name, whether it is on, and a value per field,
 * secrets included (empty: keep the stored one). It shows `stored` as it is now with the person's
 * unsaved edits over it. A stored secret is kept only while the thing
 * connects to the same place. `thing` names it in errors ("Give the Channel a name.").
 */
export function useKindForm({
  fields,
  stored,
  fill = {},
  draft: given = { edits: {}, cleared: [] },
  defaultName,
  thing,
  id,
}: {
  fields: readonly KindField[]
  stored?: Stored
  /** Values a link filled in for a new one, by field key. */
  fill?: Record<string, string>
  /** Unsaved changes to begin with, carried over from another form. */
  draft?: KindDraft
  defaultName: string
  thing: string
  /** The id of a field's input, by key; "name" is the name's. */
  id: (key: string) => string
}) {
  // What a new one starts with, and what a stored one shows for a setting it lacks. Kept from the
  // first render, since the link that filled it in may leave the address.
  const [initial] = useState(() => ({
    name: defaultName,
    settings: Object.fromEntries(fields.map((f) => [f.key, fill[f.key] ?? f.default ?? ""])),
  }))
  const savedAs = (of?: Stored): Record<string, string> => ({
    ...Object.fromEntries(
      fields.map((f) => [f.key, f.type === "secret" ? "" : (of?.settings[f.key] ?? initial.settings[f.key])]),
    ),
    name: of?.name ?? initial.name,
    enabled: String(of?.enabled ?? true),
  })
  const saved = savedAs(stored)
  // Only what the person changed. The rest shows what is stored now, so a poll or another save
  // reaches the form, and saving never puts an old value back.
  const [draft, setDraft] = useState(given)
  const { cleared } = draft
  const { name, enabled, ...values } = shown(draft.edits, saved)
  const edit = (change: typeof typeText, key: string, v: string) =>
    setDraft((old) => ({ ...old, edits: change(old.edits, saved, key, v) }))
  const moved =
    !!stored &&
    fields.some((f) => f.endpoint && endpointText(f, values[f.key]) !== endpointText(f, stored.settings[f.key]))
  const isStored = (f: KindField) => f.type === "secret" && !!stored?.secretsSet.includes(f.key)
  const off = (f: KindField) => !!f.enabledBy && values[f.enabledBy] !== "true"
  const required = fields.filter(
    (f) =>
      f.required && !f.generated && f.type !== "select" && f.type !== "bool" && !(isStored(f) && !moved) && !off(f),
  )
  const { errors, check, clear } = useFieldErrors<string>({
    name: id("name"),
    ...Object.fromEntries(required.map((f) => [f.key, id(f.key)])),
  })
  return {
    fields,
    id,
    name,
    setName: (v: string) => {
      clear("name")
      edit(typeText, "name", v)
    },
    enabled: enabled === "true",
    setEnabled: (v: boolean) => edit(choose, "enabled", String(v)),
    values,
    set: (key: string, v: string) => {
      clear(key)
      const { type } = fields.find((f) => f.key === key)!
      edit(type === "bool" || type === "select" ? choose : typeText, key, v)
    },
    cleared,
    toggleCleared: (key: string) =>
      setDraft(({ edits, cleared: old }) => ({
        edits,
        cleared: old.includes(key) ? old.filter((k) => k !== key) : [...old, key],
      })),
    moved,
    isStored,
    off,
    errors,
    /** What a draft guard compares, and what a save hands to `unsent`. */
    draft: { edits: changed(draft.edits, saved), cleared },
    /** What the person changed after `sent` went out, once that is saved as `now`; undefined when nothing. */
    unsent: (sent: KindDraft, now: Stored): KindDraft | undefined => {
      const left = {
        edits: leftAfter(draft.edits, sent.edits, savedAs(now)),
        cleared: cleared.filter((key) => !sent.cleared.includes(key)),
      }
      return Object.keys(left.edits).length + left.cleared.length > 0 ? left : undefined
    },
    /** Goes on with only `left` unsaved. */
    keep: (left: KindDraft) => setDraft(left),
    /** Marks the fields left empty; false while any is. */
    validate: () =>
      check({
        name: missing(name, `Give the ${thing} a name.`),
        ...Object.fromEntries(required.map((f) => [f.key, missing(values[f.key] ?? "", `Fill in ${f.label}.`)])),
      }),
  }
}

export type KindForm = ReturnType<typeof useKindForm>

/**
 * The field a fix focuses: the port that clashes, where the thing connects, or its first secret.
 * undefined when the kind has no such field.
 */
export function fixField(
  fields: readonly KindField[],
  values: Record<string, string>,
  setting: FixSetting,
  port?: string,
) {
  fields = fields.filter((f) => !f.generated)
  const value = (f: KindField) => values[f.key] || f.default
  switch (setting) {
    case "port":
      return fields.find((f) => f.key.endsWith("_port") && value(f) === port)?.key
    case "address":
      return (
        fields.find((f) => f.endpoint && (f.type === "url" || f.type === "text"))?.key ??
        fields.find((f) => f.endpoint && f.type !== "secret")?.key
      )
    case "credentials":
      return fields.find((f) => f.type === "secret")?.key
  }
}
