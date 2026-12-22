import { useState } from "react"

/**
 * The problems a form found before it sent anything, by field. `check` shows them and moves
 * focus to the first field with one, and returns false so the submit stops. Editing a field
 * calls `clear` for it. The server's own refusals still show in a FormError.
 */
export function useFieldErrors<K extends string>(ids: Record<K, string>) {
  const [errors, setErrors] = useState<Partial<Record<K, string>>>({})
  return {
    errors,
    check(found: Partial<Record<K, string | false | undefined>>): boolean {
      const keys = Object.keys(ids) as K[]
      const next: Partial<Record<K, string>> = {}
      for (const k of keys) {
        const message = found[k]
        if (typeof message === "string" && message) next[k] = message
      }
      setErrors(next)
      const first = keys.find((k) => next[k])
      if (first) document.getElementById(ids[first])?.focus()
      return !first
    },
    clear(key: K) {
      setErrors((e) => (e[key] ? { ...e, [key]: undefined } : e))
    },
  }
}

/** The message when the text is empty, as an error for `check`. */
export const missing = (value: string, message: string) => !value.trim() && message

/** The attributes an input takes when its Field shows an error, so a screen reader reads it with the input. */
export function invalid(id: string, error: string | undefined) {
  return error ? ({ "aria-invalid": true, "aria-describedby": `${id}-error` } as const) : {}
}
