import type { ReactNode } from "react"

import { Field } from "@/components/page"
import { Input } from "@/components/ui/input"
import { RadioGroupItem } from "@/components/ui/radio-group"
import { invalid } from "@/lib/field-errors"

/** One choice of a RadioGroup as a bordered card: its name and what it means. */
export function RadioCard({ id, value, title, children }: { id: string; value: string; title: string; children: ReactNode }) {
  return (
    <label htmlFor={id} className="flex cursor-pointer items-start gap-3 rounded-lg border p-3 has-[[data-state=checked]]:border-primary">
      <RadioGroupItem id={id} value={value} className="mt-0.5" aria-labelledby={`${id}-title`} aria-describedby={`${id}-hint`} />
      <span className="flex min-w-0 flex-col gap-1">
        <span id={`${id}-title`} className="font-medium">
          {title}
        </span>
        <span id={`${id}-hint`} className="break-words text-muted-foreground">
          {children}
        </span>
      </span>
    </label>
  )
}

/** A whole number of days, as typed. `error` is what is wrong with it. */
export function DaysField({ id, label, value, onChange, error }: { id: string; label: string; value: string; onChange: (value: string) => void; error?: string }) {
  return (
    <Field id={id} label={label} error={error}>
      <Input id={id} {...invalid(id, error)} type="number" min={1} step={1} value={value} onChange={(e) => onChange(e.target.value)} className="w-32" />
    </Field>
  )
}
