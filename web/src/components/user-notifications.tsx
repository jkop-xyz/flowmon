import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Plus, Send } from "lucide-react"
import { useState } from "react"

import { ChannelSheet, LastTest } from "@/components/notification-channels"
import { FormError, QueryError, SectionSkeleton } from "@/components/page"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Switch } from "@/components/ui/switch"
import {
  fetchNotificationRules,
  myNotifications,
  notificationsOf,
  userRecipient,
  type Channel,
  type UserNotifications,
  type UserNotificationsApi,
} from "@/lib/api"
import { inputOf, target } from "@/lib/channels"

/** The query that holds a user's notification settings: yours is shared with the Rules tab. */
const keyOf = (api: UserNotificationsApi) => (api.base === myNotifications.base ? ["my-notifications"] : ["user-notifications", api.base])

/**
 * How one user is reached when a Rule or Report names them: their email address, if they
 * ask for it, and their own Channels, which only they and the admins can see. Also which of
 * the Rules that name them they want, since turning one off here changes nothing for the
 * others. `self` words it for the signed-in user.
 */
export function UserNotificationsPanel({ api, self }: { api: UserNotificationsApi; self: boolean }) {
  const queryClient = useQueryClient()
  const key = keyOf(api)
  const query = useQuery({ queryKey: key, queryFn: ({ signal }) => api.fetch(signal) })
  const rules = useQuery({ queryKey: ["notification-rules"], queryFn: ({ signal }) => fetchNotificationRules(signal) })
  // "new", a Channel's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  const refresh = () => void queryClient.invalidateQueries({ queryKey: key })
  const save = useMutation({
    mutationFn: (u: { useEmail?: boolean; mutedRules?: string[] }) => api.save(u),
    onSuccess: (n) => queryClient.setQueryData(key, n),
  })
  const toggle = useMutation({ mutationFn: (c: Channel) => api.channels.update(c.id, inputOf(c, !c.enabled)), onSuccess: refresh })
  const test = useMutation({ mutationFn: (c: Channel) => api.channels.test(c.id), onSettled: refresh })

  if (query.isPending) return <SectionSkeleton rows={3} />
  if (query.isError) return <QueryError title="Couldn't load the notification settings" error={query.error} />
  const n: UserNotifications = query.data
  const who = self ? "you" : n.username
  const naming = (rules.data ?? []).filter((r) => r.recipients.includes(userRecipient(n.id)))
  const edited = n.channels.find((c) => c.id === editing)
  return (
    <div className="flex flex-col gap-5">
      {n.problem && (
        <Alert variant="warning">
          <AlertDescription>
            Rules and Reports that name {who} send nothing yet: {n.problem}. {self ? "Add a Channel below, or ask for email." : ""}
          </AlertDescription>
        </Alert>
      )}

      <section className="flex flex-col gap-2">
        <h3 className="text-sm font-medium">Email</h3>
        <label className="flex items-center gap-3 text-sm">
          <Switch
            checked={n.email.use}
            disabled={save.isPending || !n.email.address}
            onCheckedChange={(useEmail) => save.mutate({ useEmail })}
            aria-label={`Send ${who} messages by email`}
          />
          <span>
            Send {who} messages at <span className="font-mono">{n.email.address || "…"}</span>
          </span>
        </label>
        {!n.email.address && (
          <p className="text-sm text-muted-foreground">
            {self ? "Add an email address in the account card above to use this." : `${n.username} has no email address on their profile.`}
          </p>
        )}
        {n.email.use && !n.email.available && (
          <p className="text-sm text-muted-foreground">
            No SMTP Channel is chosen for users' email yet, so this does nothing until an admin picks one on the Channels tab.
          </p>
        )}
      </section>

      <section className="flex flex-col gap-3">
        <div className="flex items-center justify-between gap-3">
          <div className="flex flex-col">
            <h3 className="text-sm font-medium">{self ? "Your Channels" : `${n.username}'s Channels`}</h3>
            <p className="text-sm text-muted-foreground">Visible only to {self ? "you" : "them"} and to admins. A Rule that names {who} sends to each one that is on.</p>
          </div>
          <Button size="sm" variant="outline" className="shrink-0" onClick={() => setEditing("new")}>
            <Plus />
            Add Channel
          </Button>
        </div>
        {n.channels.length === 0 ? (
          <p className="text-sm text-muted-foreground">None yet. Add an ntfy topic or a webhook, then send it a test message.</p>
        ) : (
          <ul className="flex flex-col gap-3">
            {n.channels.map((c) => (
              <li key={c.id} className="flex flex-col gap-3 rounded-xl border p-4">
                <div className="flex items-start gap-3">
                  <div className="flex min-w-0 flex-1 flex-col gap-1">
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-medium">{c.name}</span>
                      <Badge variant="secondary">{c.kindName}</Badge>
                      {!c.enabled && <Badge variant="outline">Off</Badge>}
                    </div>
                    <p className="truncate font-mono text-xs text-muted-foreground" title={target(c)}>
                      {target(c)}
                    </p>
                  </div>
                  <label className="flex shrink-0 items-center gap-2 text-sm">
                    <Switch checked={c.enabled} disabled={toggle.isPending || !!c.problem} onCheckedChange={() => toggle.mutate(c)} aria-label={`${c.name} is on`} />
                    <span className="sr-only sm:not-sr-only">{c.enabled ? "On" : "Off"}</span>
                  </label>
                </div>
                {c.problem && (
                  <Alert variant="warning">
                    <AlertDescription>{c.problem}</AlertDescription>
                  </Alert>
                )}
                <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                  <LastTest channel={c} now={query.dataUpdatedAt} sending={test.isPending && test.variables?.id === c.id} />
                  <div className="ml-auto flex items-center gap-2">
                    <Button size="sm" variant="outline" disabled={test.isPending || !!c.problem} onClick={() => test.mutate(c)}>
                      <Send />
                      {test.isPending && test.variables?.id === c.id ? "Sending…" : "Send test"}
                    </Button>
                    <Button size="sm" variant="outline" onClick={() => setEditing(c.id)}>
                      Edit
                    </Button>
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
        <FormError error={toggle.error ?? test.error} />
      </section>

      <section className="flex flex-col gap-2">
        <h3 className="text-sm font-medium">Rules that tell {who}</h3>
        {naming.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Rule names {who} yet. An operator or admin picks users on the Rules tab.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {naming.map((r) => {
              const told = !n.mutedRules.includes(r.id)
              return (
                <li key={r.id}>
                  <label className="flex items-start gap-3 text-sm">
                    <Switch
                      className="mt-0.5"
                      checked={told}
                      disabled={save.isPending}
                      onCheckedChange={(on) => save.mutate({ mutedRules: on ? n.mutedRules.filter((m) => m !== r.id) : [...n.mutedRules, r.id] })}
                      aria-label={`Tell ${who} about ${r.name}`}
                    />
                    <span className="min-w-0">
                      {r.name}
                      {!r.enabled && <span className="text-muted-foreground"> (the Rule is off for everyone)</span>}
                      <span className="block text-muted-foreground">{r.sentence}</span>
                    </span>
                  </label>
                </li>
              )
            })}
          </ul>
        )}
        <FormError error={save.error} />
      </section>

      <ChannelSheet
        key={editing ?? "closed"}
        api={api.channels}
        kinds={n.kinds}
        channel={edited}
        open={editing !== null && (editing === "new" || !!edited)}
        onClose={() => setEditing(null)}
        onSaved={refresh}
      />
    </div>
  )
}

/** Your notifications, on your profile. */
export function UserNotificationsCard() {
  return (
    <Card>
      <CardHeader>
        <CardTitle>Notifications</CardTitle>
        <CardDescription>
          When a Rule or Report names you, Flowmon sends to the Channels and email address you set up here. Others who are named still get theirs.
        </CardDescription>
      </CardHeader>
      <CardContent>
        <UserNotificationsPanel api={myNotifications} self />
      </CardContent>
    </Card>
  )
}

/** An admin's view of one user's notification settings, from the Users card. */
export function UserNotificationsSheet({ userId, username, onClose }: { userId: string; username: string; onClose: () => void }) {
  return (
    <Sheet open onOpenChange={(o) => !o && onClose()}>
      <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-lg">
        <SheetHeader>
          <SheetTitle>Notifications of {username}</SheetTitle>
          <SheetDescription>Their email choice and personal Channels. Only they and admins can see these.</SheetDescription>
        </SheetHeader>
        <div className="min-h-0 flex-1 overflow-y-auto px-4 pb-4">
          <UserNotificationsPanel api={notificationsOf(userId)} self={false} />
        </div>
      </SheetContent>
    </Sheet>
  )
}
