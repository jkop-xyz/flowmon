import { useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { Field, FormActions, FormError } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { changePassword } from "@/lib/users"
import { useSaveMutation } from "@/lib/query-client"
import { roots } from "@/lib/queries"

/**
 * Asks for the current password and a new one twice. Used on the Profile and, with a one-time password, on its own.
 * `first` is for an account that has no password yet, so there is no current one to ask for.
 */
export function ChangePasswordForm({ first = false, onDone, size = "sm" }: { first?: boolean; onDone?: () => void; size?: "sm" | "default" }) {
  const queryClient = useQueryClient()
  const [current, setCurrent] = useState("")
  const [next, setNext] = useState("")
  const [repeat, setRepeat] = useState("")
  const save = useSaveMutation({
    mutationFn: () => changePassword(current, next),
    onSuccess: async () => {
      setCurrent("")
      setNext("")
      setRepeat("")
      await queryClient.invalidateQueries({ queryKey: roots.session })
      for (const queryKey of [roots.sessions, roots.twoFactor, roots.mySSO]) void queryClient.invalidateQueries({ queryKey })
      onDone?.()
    },
  }, { success: first ? "Password set." : "Password changed.", failed: first ? "Couldn't set the password" : "Couldn't change the password" })
  const { errors, check, clear } = useFieldErrors({ current: "current-password", next: "new-password", repeat: "repeat-password" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = {
      current: !first && missing(current, "Enter your current password."),
      next: next.length < 10 && "Use at least 10 characters.",
      repeat: repeat !== next && "The two new passwords differ.",
    }
    if (check(found)) save.mutate()
  }

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      {!first && (
        <Field id="current-password" label="Current password" error={errors.current}>
          <Input
            id="current-password"
            {...invalid("current-password", errors.current)}
            type="password"
            autoComplete="current-password"
            value={current}
            onChange={(e) => {
              clear("current")
              setCurrent(e.target.value)
            }}
          />
        </Field>
      )}
      <Field id="new-password" label="New password" error={errors.next} hint="At least 10 characters.">
        <Input
          id="new-password"
          {...invalid("new-password", errors.next)}
          type="password"
          autoComplete="new-password"
          value={next}
          onChange={(e) => {
            clear("next")
            setNext(e.target.value)
          }}
        />
      </Field>
      <Field id="repeat-password" label="Repeat the new password" error={errors.repeat}>
        <Input
          id="repeat-password"
          {...invalid("repeat-password", errors.repeat)}
          type="password"
          autoComplete="new-password"
          value={repeat}
          onChange={(e) => {
            clear("repeat")
            setRepeat(e.target.value)
          }}
        />
      </Field>
      <FormError error={save.error} />
      <FormActions>
        <Button type="submit" size={size} disabled={save.isPending}>
          {save.isPending ? "Saving…" : first ? "Set password" : "Change password"}
        </Button>
      </FormActions>
    </form>
  )
}
