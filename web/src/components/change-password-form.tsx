import { useMutation, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { Field, FormActions, FormError } from "@/components/page"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { changePassword } from "@/lib/users"

/** Asks for the current password and a new one twice. Used on the Profile and, with a one-time password, on its own. */
export function ChangePasswordForm({ onDone, size = "sm" }: { onDone?: () => void; size?: "sm" | "default" }) {
  const queryClient = useQueryClient()
  const [current, setCurrent] = useState("")
  const [next, setNext] = useState("")
  const [repeat, setRepeat] = useState("")
  const save = useMutation({
    mutationFn: () => changePassword(current, next),
    onSuccess: async () => {
      setCurrent("")
      setNext("")
      setRepeat("")
      await queryClient.invalidateQueries({ queryKey: ["session"] })
      void queryClient.invalidateQueries({ queryKey: ["sessions"] })
      onDone?.()
    },
  })
  const mismatch = repeat !== "" && next !== repeat
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!mismatch) save.mutate()
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-4">
      <Field id="current-password" label="Current password">
        <Input
          id="current-password"
          type="password"
          autoComplete="current-password"
          value={current}
          onChange={(e) => setCurrent(e.target.value)}
          required
        />
      </Field>
      <Field id="new-password" label="New password" hint="At least 10 characters.">
        <Input
          id="new-password"
          type="password"
          autoComplete="new-password"
          minLength={10}
          value={next}
          onChange={(e) => setNext(e.target.value)}
          required
        />
      </Field>
      <Field id="repeat-password" label="Repeat the new password">
        <Input
          id="repeat-password"
          type="password"
          autoComplete="new-password"
          value={repeat}
          onChange={(e) => setRepeat(e.target.value)}
          aria-invalid={mismatch}
          required
        />
      </Field>
      {mismatch && <p className="text-sm text-destructive">The two new passwords differ.</p>}
      <FormError error={save.error} />
      <FormActions>
        <Button type="submit" size={size} disabled={save.isPending || mismatch}>
          {save.isPending ? "Saving…" : "Change password"}
        </Button>
      </FormActions>
    </form>
  )
}
