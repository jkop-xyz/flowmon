import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { ApiTokensRow } from "@/components/api-tokens-card"
import { ChangePasswordForm } from "@/components/change-password-form"
import { CollapsibleRow, RowList } from "@/components/collapsible-row"
import { SSORow } from "@/components/sso-card"
import { TwoFactorRow } from "@/components/two-factor-card"
import { UserNotificationsRow } from "@/components/user-notifications"
import { Field, FormActions, FormError, Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { useCan, useSession } from "@/hooks/use-can"
import { useConfirm } from "@/hooks/use-confirm"
import { invalid, useFieldErrors } from "@/lib/field-errors"
import { ResponsiveTable } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { endOtherSessions, endSession, roleLabel, saveEmail, type Profile } from "@/lib/users"
import { useSaveMutation } from "@/lib/query-client"
import { profileQuery, roots, sessionsQuery, twoFactorQuery } from "@/lib/queries"

/**
 * Your own account, one row per part: email address, notifications, password, two-factor sign-in,
 * API tokens and where you are signed in. Rows are closed unless one needs you.
 */
export function ProfilePage() {
  const query = useQuery(profileQuery())
  return (
    <Page narrow className="max-w-3xl">
      <RefreshError what="your profile" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load your profile" error={query.error} />
      ) : (
        <RowList>
          <AccountRow key={query.data.profile.username} profile={query.data.profile} now={query.dataUpdatedAt} />
          <UserNotificationsRow />
          <PasswordRow />
          <TwoFactorRow />
          <SSORow />
          <ApiTokensRow permissions={query.data.profile.permissions} />
          <SessionsRow />
        </RowList>
      )}
    </Page>
  )
}

function AccountRow({ profile, now }: { profile: Profile; now: number }) {
  const queryClient = useQueryClient()
  const [email, setEmail] = useState(profile.email)
  const save = useSaveMutation({
    mutationFn: () => saveEmail(email.trim()),
    onSuccess: (r) => {
      queryClient.setQueryData(profileQuery().queryKey, r)
      setEmail(r.profile.email)
    },
  }, { success: "Email saved.", failed: "Couldn't save the email" })
  const { errors, check, clear } = useFieldErrors({ email: "profile-email" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const text = email.trim()
    if (check({ email: text !== "" && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(text) && "Enter an address such as you@example.org, or leave it empty." })) save.mutate()
  }
  const changed = email.trim() !== profile.email
  return (
    <CollapsibleRow
      id="account"
      heading="h2"
      title="Account"
      subtitle={`${profile.username} · ${roleLabel(profile.role)}`}
      summary={<span className="text-sm text-muted-foreground">{profile.email || "No email address"}</span>}
    >
      <p className="text-sm text-muted-foreground">
        {profile.lastLoginAt ? (
          <>
            Last signed in <TimeAgo iso={profile.lastLoginAt} now={now} />.
          </>
        ) : (
          "You haven't signed in before."
        )}
      </p>
      <form onSubmit={submit} noValidate className="flex flex-col gap-4">
        <Field id="profile-email" label="Email address" error={errors.email} hint="Optional. Flowmon uses it for notifications you choose to get.">
          <Input
            id="profile-email"
            {...invalid("profile-email", errors.email)}
            type="email"
            autoComplete="email"
            value={email}
            onChange={(e) => {
              save.reset()
              clear("email")
              setEmail(e.target.value)
            }}
            placeholder="e.g. you@example.org"
          />
        </Field>
        <FormError error={save.error} />
        <FormActions>
          <Button type="submit" size="sm" disabled={save.isPending || !changed}>
            {save.isSuccess && !changed ? "Saved" : "Save"}
          </Button>
        </FormActions>
      </form>
    </CollapsibleRow>
  )
}

/**
 * Open by itself for a user who must change their password. An account that signs in only through single
 * sign-on has none: an admin can set one here, as a way in when the provider is down, and others ask an admin.
 */
function PasswordRow() {
  const mustChange = useSession()?.mustChangePassword ?? false
  const admin = useCan("users:admin")
  const none = useQuery(twoFactorQuery()).data?.password === false
  return (
    <CollapsibleRow
      id="password"
      heading="h2"
      title="Password"
      summary={none && <span className="text-sm text-muted-foreground">None</span>}
      attention={mustChange}
    >
      {!none ? (
        <p className="text-sm text-muted-foreground">Changing it keeps this session and ends your others.</p>
      ) : (
        <p className="text-sm text-muted-foreground">
          You sign in with single sign-on, and this account has no password.{" "}
          {admin
            ? "With one you can still sign in when your identity provider is down. Setting it keeps this session and ends your others."
            : "An admin can give it one on the Users page."}
        </p>
      )}
      {(!none || admin) && <ChangePasswordForm first={none} />}
    </CollapsibleRow>
  )
}

function SessionsRow() {
  const queryClient = useQueryClient()
  const query = useQuery(sessionsQuery())
  const refresh = () => queryClient.invalidateQueries({ queryKey: roots.sessions })
  const confirm = useConfirm()
  const end = useSaveMutation({
    mutationFn: endSession,
    onSuccess: refresh,
  }, { success: "Session ended.", failed: "Couldn't end the session" })
  const endOthers = useSaveMutation({
    mutationFn: endOtherSessions,
    onSuccess: refresh,
  }, { success: "Other sessions ended.", failed: "Couldn't end the other sessions" })
  const sessions = query.data?.sessions ?? []
  const others = sessions.filter((s) => !s.current).length
  const opens = useOpenRows()
  const endButton = (s: (typeof sessions)[number]) => (
    <Button size="sm" variant="ghost" disabled={end.isPending} onClick={async () => {
        const ok = await confirm({
          title: `End the session on ${s.browser}?`,
          body: <p>That browser is signed out at once. It can sign in again.</p>,
          confirmLabel: "End session",
          destructive: true,
        })
        if (ok) end.mutate(s.id)
      }}>
      End
    </Button>
  )

  return (
    <CollapsibleRow
      id="sessions"
      heading="h2"
      title="Sessions"
      summary={
        query.data && <span className="text-sm text-muted-foreground">{sessions.length === 1 ? "1 session" : `${sessions.length} sessions`}</span>
      }
      action={
        others > 0 && (
          <Button
            size="sm"
            variant="outline"
            disabled={endOthers.isPending}
            onClick={async () => {
              const ok = await confirm({
                title: `End ${others === 1 ? "the other session" : `${others} other sessions`}?`,
                body: <p>Every browser signed in as you except this one is signed out. They can sign in again.</p>,
                confirmLabel: "End other sessions",
                destructive: true,
              })
              if (ok) endOthers.mutate()
            }}
          >
            End all other sessions
          </Button>
        )
      }
    >
      <p className="text-sm text-muted-foreground">Where you are signed in. End one you don't recognise or no longer use.</p>
      <RefreshError what="your sessions" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load your sessions" error={query.error} />
      ) : (
        <ResponsiveTable
          label="Sessions"
          rows={sessions}
          rowKey={(s) => String(s.id)}
          columns={[
            {
              id: "browser",
              header: "Browser",
              className: "whitespace-nowrap font-medium",
              cell: (s) => (
                <>
                  {s.browser}
                  {s.current && (
                    <Badge variant="secondary" className="ml-2">
                      This session
                    </Badge>
                  )}
                </>
              ),
              phone: {
                slot: "title",
                cell: (s) => (
                  <>
                    {s.browser}
                    {s.current && <span className="font-normal text-muted-foreground"> · this session</span>}
                  </>
                ),
              },
            },
            {
              id: "address",
              header: "Address",
              className: "font-mono text-ident",
              cell: (s) => s.clientIp || "—",
              phone: { slot: "detail", cell: (s) => <span className="font-mono">{s.clientIp || "—"}</span> },
            },
            {
              id: "started",
              header: "Started",
              className: "whitespace-nowrap text-muted-foreground",
              cell: (s) => <TimeAgo iso={s.createdAt} now={query.dataUpdatedAt} />,
              phone: { slot: "detail", cell: (s) => <>started <TimeAgo iso={s.createdAt} now={query.dataUpdatedAt} /></> },
            },
            {
              id: "last-seen",
              header: "Last seen",
              className: "whitespace-nowrap text-muted-foreground",
              cell: (s) => <TimeAgo iso={s.lastSeenAt} now={query.dataUpdatedAt} />,
              phone: "value",
            },
            { id: "actions", header: <span className="sr-only">Actions</span>, th: { className: "w-0" }, cell: (s) => !s.current && endButton(s), phone: "hidden" },
          ]}
          open={(s) => opens(String(s.id), !s.current && endButton(s))}
        />
      )}
      <FormError error={end.error ?? endOthers.error} />
    </CollapsibleRow>
  )
}
