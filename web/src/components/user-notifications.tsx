import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Send } from "lucide-react"
import { useState } from "react"

import { AddButton } from "@/components/add-button"
import type { FixSetting } from "@/lib/diagnosis"
import { ChannelSheet, LastTest } from "@/components/notification-channels"
import { CollapsibleRow } from "@/components/collapsible-row"
import { Diagnosis } from "@/components/diagnosis"
import { FormError, QueryError, Section, SectionSkeleton } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Status } from "@/components/status"
import { Alert, AlertDescription } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { Switch } from "@/components/ui/switch"
import { useSaveMutation } from "@/lib/query-client"
import {
  myNotifications,
  notificationsOf,
  userRecipient,
  type Channel,
  type UserNotifications,
  type UserNotificationsApi,
} from "@/lib/api"
import { inputOf, target } from "@/lib/channels"
import { notificationReportsQuery, notificationRulesQuery, userNotificationsQuery } from "@/lib/queries"
import { withSaved } from "@/lib/saved"

/** The muted Rules with `rule` told or muted, the rest as they are. */
function told(now: UserNotifications, rule: string, on: boolean) {
  const muted = now.mutedRules.filter((m) => m !== rule)
  return on ? muted : [...muted, rule]
}

/**
 * How one user is reached when a Rule or Report names them: their email address, if they
 * ask for it, and their own Channels, which only they and the admins can see. Also which of
 * the Rules that name them they want, since turning one off here changes nothing for the
 * others. `self` words it for the signed-in user.
 */
export function UserNotificationsPanel({ api, self }: { api: UserNotificationsApi; self: boolean }) {
  const queryClient = useQueryClient()
  const { queryKey: key } = userNotificationsQuery(api)
  const query = useQuery(userNotificationsQuery(api))
  const rules = useQuery(notificationRulesQuery())
  // "new", a Channel's id, or nothing for a closed sheet.
  const [editing, setEditing] = useState<string | null>(null)
  // The setting a fix opened the sheet at.
  const [focus, setFocus] = useState<FixSetting>()
  // Counts the sheet's openings, so each starts afresh.
  const [opening, setOpening] = useState(0)
  const edit = (id: string | null, at?: FixSetting) => {
    setEditing(id)
    setFocus(at)
    setOpening((n) => n + 1)
  }
  const refresh = (saved?: Channel) => {
    if (saved) queryClient.setQueryData(key, (old) => old && { ...old, channels: withSaved(old.channels, saved)! })
    void queryClient.invalidateQueries({ queryKey: key })
  }
  type Patch = { useEmail?: boolean; mutedRules?: string[] }
  /** One thing that changed, as a function of the settings as they are when it runs, so Undo never puts back an older snapshot. */
  type Change = { apply: (now: UserNotifications) => Patch; revert: (now: UserNotifications) => Patch; show: string; said: string }
  const put = async (patch: (now: UserNotifications) => Patch) => {
    const now = queryClient.getQueryData<UserNotifications>(key) ?? (await api.fetch())
    const n = await api.save(patch(now))
    queryClient.setQueryData(key, n)
    return n
  }
  const save = useSaveMutation({
    mutationFn: (c: Change) => put(c.apply),
  }, { success: (c) => c.said, undo: (c) => put(c.revert), failed: "Couldn't save that", show: (c) => c.show })
  const toggle = useSaveMutation({
    mutationFn: (c: Channel) => api.channels.update(c.id, inputOf(c, !c.enabled)),
    onSuccess: refresh,
  }, {
    success: (c) => `${c.name} is ${c.enabled ? "off" : "on"}.`,
    undo: async (c) => {
      const now = queryClient.getQueryData<UserNotifications>(key)?.channels.find((x) => x.id === c.id) ?? c
      refresh(await api.channels.update(c.id, inputOf(now, c.enabled)))
    },
    failed: "Couldn't change the Channel",
    show: (c) => `user-channel-${c.id}`,
  })
  const test = useMutation({ mutationFn: (c: Channel) => api.channels.test(c.id), onSettled: () => refresh() })

  if (query.isPending) return <SectionSkeleton rows={3} />
  if (query.isLoadingError) return <QueryError title="Couldn't load the notification settings" error={query.error} />
  const n: UserNotifications = query.data
  const who = self ? "you" : n.username
  const naming = (rules.data ?? []).filter((r) => r.recipients.includes(userRecipient(n.id)))
  const edited = n.channels.find((c) => c.id === editing)
  return (
    <div className="flex flex-col gap-5">
      <RefreshError what="the notification settings" query={query} />
      {n.problem && (
        <Alert variant="warning">
          <AlertDescription>
            Rules and Reports that name {who} send nothing yet: {n.problem}. {self ? "Add a Channel below, or ask for email." : ""}
          </AlertDescription>
        </Alert>
      )}

      <Section sub title={"Email"} className="gap-2">
        <label className="flex items-center gap-3 text-sm">
          <Switch
            id="user-email-switch"
            checked={n.email.use}
            disabled={save.isPending || !n.email.address}
            onCheckedChange={(useEmail) =>
              save.mutate({
                apply: () => ({ useEmail }),
                revert: () => ({ useEmail: !useEmail }),
                show: "user-email-switch",
                said: useEmail ? `Email to ${who} is on.` : `Email to ${who} is off.`,
              })
            }
            aria-label={`Send ${who} messages by email`}
          />
          <span>
            Send {who} messages at <span className="font-mono">{n.email.address || "…"}</span>
          </span>
        </label>
        {!n.email.address && (
          <p className="text-sm text-muted-foreground">
            {self ? "Add an email address under Account above to use this." : `${n.username} has no email address on their profile.`}
          </p>
        )}
        {n.email.use && !n.email.available && (
          <p className="text-sm text-muted-foreground">
            No SMTP Channel is chosen for users' email yet, so this does nothing until an admin picks one on the Channels tab.
          </p>
        )}
      </Section>

      <Section
        sub
        title={self ? "Your Channels" : `${n.username}'s Channels`}
        description={<>Visible only to {self ? "you" : "them"} and to admins.</>}
        hint={<>A Rule that names {who} sends to each one that is on.</>}
        action={<AddButton noun="Channel" onClick={() => edit("new")} />}
      >
        {n.channels.length === 0 ? (
          <p className="text-sm text-muted-foreground">None yet. Add an ntfy topic or a webhook, then send it a test message.</p>
        ) : (
          <ul className="flex flex-col gap-3">
            {n.channels.map((c) => (
              <li key={c.id} className="flex flex-col gap-3 rounded-lg border p-4">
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
                    <Switch id={`user-channel-${c.id}`} checked={c.enabled} disabled={toggle.isPending || !!c.problem} onCheckedChange={() => toggle.mutate(c)} aria-label={`${c.name} is on`} />
                    <span className="sr-only sm:not-sr-only">{c.enabled ? "On" : "Off"}</span>
                  </label>
                </div>
                {c.problem && (
                  <Alert variant="warning">
                    <AlertDescription>
                      <Diagnosis compact diagnosis={c.problem} />
                    </AlertDescription>
                  </Alert>
                )}
                <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
                  <LastTest
                    channel={c}
                    now={query.dataUpdatedAt}
                    sending={test.isPending && test.variables?.id === c.id}
                    fixes={{ focus: (at) => edit(c.id, at) }}
                  />
                  <div className="ml-auto flex items-center gap-2">
                    <Button size="sm" variant="outline" disabled={test.isPending || !!c.problem} onClick={() => test.mutate(c)}>
                      <Send />
                      {test.isPending && test.variables?.id === c.id ? "Sending…" : "Send test"}
                    </Button>
                    <Button size="sm" variant="outline" onClick={() => edit(c.id)}>
                      Edit
                    </Button>
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
        <FormError error={toggle.error ?? test.error} />
      </Section>

      <Section sub title={<>Rules that tell {who}</>} className="gap-2">
        {naming.length === 0 ? (
          <p className="text-sm text-muted-foreground">No Rule names {who} yet. An operator or admin picks users on the Rules tab.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {naming.map((r) => {
              const isTold = !n.mutedRules.includes(r.id)
              return (
                <li key={r.id}>
                  <label className="flex items-start gap-3 text-sm">
                    <Switch
                      id={`user-rule-${r.id}`}
                      className="mt-0.5"
                      checked={isTold}
                      disabled={save.isPending}
                      onCheckedChange={(on) =>
                        save.mutate({
                          apply: (now) => ({ mutedRules: told(now, r.id, on) }),
                          revert: (now) => ({ mutedRules: told(now, r.id, !on) }),
                          show: `user-rule-${r.id}`,
                          said: on ? `${who === "you" ? "You'll" : `${who} will`} be told about ${r.name}.` : `${who === "you" ? "You" : who} won't be told about ${r.name}.`,
                        })
                      }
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
      </Section>

      <ChannelSheet
        key={opening}
        api={api.channels}
        kinds={n.kinds}
        channel={edited}
        open={editing !== null && (editing === "new" || !!edited)}
        focus={focus}
        onClose={() => edit(null)}
        onSaved={refresh}
        onAdded={setEditing}
      />
    </div>
  )
}

/**
 * Your notifications, on your profile, as a row: how messages reach you. It opens by itself while
 * a Rule or Report names you but nothing reaches you.
 */
export function UserNotificationsRow() {
  const mine = useQuery(userNotificationsQuery(myNotifications))
  const rules = useQuery(notificationRulesQuery())
  const reports = useQuery(notificationReportsQuery())
  const n = mine.data
  const me = n && userRecipient(n.id)
  const named = !!me && [...(rules.data ?? []), ...(reports.data ?? [])].some((r) => r.enabled && r.recipients.includes(me))
  const reach = n && reachedBy(n)
  return (
    <CollapsibleRow
      id="notifications"
      heading="h2"
      title="Notifications"
      hint="Others that a Rule or Report names still get their own messages."
      summary={n && <Status tone={n.problem ? (named ? "warning" : "idle") : "ok"} label={reach ?? "Nothing reaches you"} />}
      attention={!!n?.problem && named}
    >
      <p className="text-sm text-muted-foreground">How Rules and Reports that name you reach you.</p>
      <UserNotificationsPanel api={myNotifications} self />
    </CollapsibleRow>
  )
}

/** How messages reach a user, in a few words ("Email and 2 Channels"), or undefined when nothing does. */
function reachedBy(n: UserNotifications) {
  const channels = n.channels.filter((c) => c.enabled).length
  const parts = [
    n.email.use && n.email.address ? "Email" : "",
    channels === 0 ? "" : channels === 1 ? "1 Channel" : `${channels} Channels`,
  ].filter(Boolean)
  return parts.length > 0 ? parts.join(" and ") : undefined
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
