import { useQuery } from "@tanstack/react-query"
import { useEffect, useRef, useState, type FormEvent } from "react"

import { Field, FormActions, FormError } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { GuardedSheet } from "@/components/guarded-sheet"
import { useDraft } from "@/hooks/use-draft"
import { SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Textarea } from "@/components/ui/textarea"
import { previewMessage, updateNotificationRule, type MessageOverride, type NotificationKind, type NotificationRule } from "@/lib/api"
import { useSaveMutation } from "@/lib/query-client"
import { overrideOf } from "@/lib/rule-fields"
import { cn } from "@/lib/utils"

type Drafts = Record<string, MessageOverride>

/** What a kind's message is now: the Rule's own parts where it has them, else the built-in ones. */
function effective(k: NotificationKind): MessageOverride {
  return { title: k.override.title || k.title, body: k.override.body || k.body }
}

/** Waits for a value to stop changing before using it. */
function useSettled<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setSettled(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return settled
}

/** Edits the title and body of a Rule's messages, with the placeholders they can use and a live preview. */
export function MessageSheet({ rule, open, onClose, onSaved }: { rule: NotificationRule; open: boolean; onClose: () => void; onSaved: () => void }) {
  return (
    <GuardedSheet thing="message" open={open} onClose={onClose}>
      <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-xl">
        <SheetHeader>
          <SheetTitle>Edit message</SheetTitle>
          <SheetDescription>{rule.name}</SheetDescription>
        </SheetHeader>
        <MessageForm rule={rule} onClose={onClose} onSaved={onSaved} />
      </SheetContent>
    </GuardedSheet>
  )
}

function MessageForm({ rule, onClose, onSaved }: { rule: NotificationRule; onClose: () => void; onSaved: () => void }) {
  const [drafts, setDrafts] = useState<Drafts>(() => Object.fromEntries(rule.kinds.map((k) => [k.kind, effective(k)])))
  const [current, setCurrent] = useState(rule.kinds[0]?.kind ?? "")
  const kind = rule.kinds.find((k) => k.kind === current) ?? rule.kinds[0]
  const draft = drafts[kind.kind]
  const lastField = useRef<"title" | "body">("body")
  const id = (k: string) => `message-${rule.id}-${k}`

  const settled = useSettled(draft, 300)
  const preview = useQuery({
    queryKey: ["message-preview", rule.id, kind.kind, settled.title, settled.body],
    queryFn: ({ signal }) => previewMessage(rule.id, { kind: kind.kind, ...overrideOf(kind, settled) }, signal),
    // not dimmed: the preview fades itself while it loads
    placeholderData: (previous) => previous,
    retry: false,
  })

  type Change = { messages: Drafts; said: string }
  const save = useSaveMutation({
    mutationFn: ({ messages }: Change) => updateNotificationRule(rule.id, { messages }),
    onSuccess: () => {
      onSaved()
      onClose()
    },
  }, {
    success: (c) => c.said,
    undo: async () => {
      await updateNotificationRule(rule.id, { messages: Object.fromEntries(rule.kinds.filter((k) => k.override.title || k.override.body).map((k) => [k.kind, k.override])) })
      onSaved()
    },
    failed: "Couldn't save the message",
  })
  const cancel = useDraft(drafts)
  const stored = () => {
    const out: Drafts = {}
    for (const k of rule.kinds) {
      const o = overrideOf(k, drafts[k.kind])
      if (o.title || o.body) out[k.kind] = o
    }
    return out
  }
  const reset = () => {
    const out = stored()
    delete out[kind.kind]
    setDrafts({ ...drafts, [kind.kind]: { title: kind.title, body: kind.body } })
    save.mutate({ messages: out, said: `${rule.name} sends its built-in message again.` })
  }
  const set = (part: "title" | "body", value: string) => {
    save.reset()
    setDrafts({ ...drafts, [kind.kind]: { ...draft, [part]: value } })
  }
  const insert = (name: string) => {
    const part = lastField.current
    set(part, `${draft[part]}{{${name}}}`)
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate({ messages: stored(), said: `The message for ${rule.name} is saved.` })
  }
  const customised = !!(kind.override.title || kind.override.body)
  const p = preview.data
  const stale = settled !== draft

  return (
    <form onSubmit={submit} noValidate className="flex min-h-0 flex-1 flex-col">
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pb-4">
        {rule.kinds.length > 1 && (
          <div className="flex flex-wrap gap-2" role="tablist" aria-label="Message">
            {rule.kinds.map((k) => (
              <Button key={k.kind} type="button" size="sm" role="tab" aria-selected={k.kind === kind.kind} variant={k.kind === kind.kind ? "default" : "outline"} onClick={() => setCurrent(k.kind)}>
                {k.label}
              </Button>
            ))}
          </div>
        )}
        <Field id={id("title")} label="Title" hint="Phone pushes show this in bold; email uses it as the subject.">
          <Input id={id("title")} value={draft.title} spellCheck={false} autoComplete="off" className="font-mono text-sm" onFocus={() => (lastField.current = "title")} onChange={(e) => set("title", e.target.value)} />
        </Field>
        <Field id={id("body")} label="Body" hint="Markdown. Each Channel turns it into what it needs: HTML for email and Telegram, an embed for Discord.">
          <Textarea id={id("body")} value={draft.body} rows={6} spellCheck={false} className="font-mono text-sm" onFocus={() => (lastField.current = "body")} onChange={(e) => set("body", e.target.value)} />
        </Field>

        <div className="flex flex-col gap-2">
          <h3 className="text-sm font-medium">Preview</h3>
          {p?.error && (
            <Alert variant="destructive" data-testid="message-error">
              <AlertDescription>
                <span className="font-mono">{p.error}</span>
                <br />
                It can't be saved like this. Until it is fixed, the preview shows the built-in message.
              </AlertDescription>
            </Alert>
          )}
          {p && (
            <div className={cn("flex flex-col gap-1 rounded-lg border bg-muted/40 p-3 text-sm", (stale || preview.isFetching) && "opacity-70")} data-testid="message-preview">
              <p className="break-words font-medium">{p.title}</p>
              <p className="whitespace-pre-line break-words">{p.body}</p>
              <p className="text-xs text-muted-foreground">{p.source === "event" ? "From this Rule's latest Event." : "From example data: this Rule has no Event of this kind yet."}</p>
            </div>
          )}
          {preview.isError && <FormError error={preview.error} />}
        </div>

        <div className="flex flex-col gap-2">
          <h3 className="text-sm font-medium">What you can use</h3>
          <p className="text-xs text-muted-foreground">
            Write {"{{.Name}}"} to insert one; click to add it to the field you were in. Functions: <code>bytes</code>, <code>rate</code> (bytes per second), <code>duration</code> (seconds), <code>time</code>, <code>link</code> (a Flowmon path), as in {'{{link "/sources"}}'}.
          </p>
          <ul className="flex flex-col divide-y rounded-lg border text-sm">
            {kind.placeholders.map((ph) => (
              <li key={ph.name} className="flex flex-wrap items-center justify-between gap-x-3 px-2.5 py-1.5">
                <button type="button" className="font-mono text-left underline-offset-4 hover:underline" onClick={() => insert(ph.name)}>
                  {ph.name}
                </button>
                <span className="min-w-0 break-words text-muted-foreground">
                  {ph.list && "list: "}
                  {ph.example === "" ? "(empty in the example)" : ph.example}
                </span>
              </li>
            ))}
          </ul>
        </div>
        <FormError error={save.error} />
      </div>
      <div className="border-t p-4">
        <FormActions>
          <Button type="button" variant="ghost" onClick={cancel}>
            Cancel
          </Button>
          {customised && (
            <Button type="button" variant="outline" disabled={save.isPending} onClick={reset}>
              Reset to default
            </Button>
          )}
          <Button type="submit" disabled={save.isPending}>
            Save
          </Button>
        </FormActions>
      </div>
    </form>
  )
}
