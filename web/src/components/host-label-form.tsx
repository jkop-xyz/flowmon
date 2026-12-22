import { useState, type FormEvent } from "react"

import { Field, FormActions, FormError } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { useDraft } from "@/hooks/use-draft"
import { createHostLabel, updateHostLabel, type HostLabel } from "@/lib/api"
import { useLabelInvalidation } from "@/lib/hosts"
import { useSaveMutation } from "@/lib/query-client"

/** Adds a Host Label, or edits one. */
export function LabelForm({ label, prefix, onDone }: { label?: HostLabel; prefix?: string; onDone: () => void }) {
  const [name, setName] = useState(label?.name ?? "")
  const [target, setTarget] = useState(label?.prefix ?? prefix ?? "")
  const cancel = useDraft({ name, target }, onDone)
  const invalidate = useLabelInvalidation()
  const save = useSaveMutation({
    mutationFn: () => {
      const body = { prefix: target.trim(), name: name.trim() }
      return label ? updateHostLabel(label.id, body) : createHostLabel(body)
    },
    onSuccess: () => {
      invalidate()
      onDone()
    },
  }, { success: label ? "Host Label saved." : "Host Label added.", failed: "Couldn't save the Host Label" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }
  const id = label?.id ?? "new"
  return (
    <form noValidate onSubmit={submit} className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-2">
        <Field id={`label-name-${id}`} label="Name">
          <Input
            id={`label-name-${id}`}
            value={name}
            onChange={(e) => setName(e.target.value)}
            maxLength={64}
            placeholder="e.g. Living room TV"
            autoFocus
          />
        </Field>
        <Field
          id={`label-prefix-${id}`}
          label="Address or prefix"
          hint="An address names one host; a prefix such as 2001:db8:1:2::/64 makes its addresses one Local Host."
        >
          <Input
            id={`label-prefix-${id}`}
            value={target}
            onChange={(e) => setTarget(e.target.value)}
            placeholder="e.g. 192.168.88.20 or fd00::/64"
            className="font-mono"
          />
        </Field>
      </div>
      <FormError error={save.error} />
      <FormActions>
        <Button type="button" size="sm" variant="ghost" onClick={cancel}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={save.isPending || !name.trim() || !target.trim()}>
          {label ? "Save" : "Add label"}
        </Button>
      </FormActions>
    </form>
  )
}
