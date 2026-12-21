import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { ApiTokensCard } from "@/components/api-tokens-card"
import { ChangePasswordForm } from "@/components/change-password-form"
import { SSOCard } from "@/components/sso-card"
import { TwoFactorCard } from "@/components/two-factor-card"
import { UserNotificationsCard } from "@/components/user-notifications"
import { Field, FormActions, FormError, Page, QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { useConfirm } from "@/hooks/use-confirm"
import { invalid, useFieldErrors } from "@/lib/field-errors"
import { ResponsiveTable } from "@/components/responsive-table"
import { useOpenRows } from "@/hooks/use-open-rows"
import { TableCell, TableHead, TableRow } from "@/components/ui/table"
import { endOtherSessions, endSession, fetchProfile, fetchSessions, roleLabel, saveEmail, type Profile } from "@/lib/users"
import { useSaveMutation } from "@/lib/query-client"

/** Your own account: email address, password and where you are signed in. */
export function ProfilePage() {
  const query = useQuery({ queryKey: ["profile"], queryFn: ({ signal }) => fetchProfile(signal) })
  return (
    <Page narrow className="max-w-3xl">
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isError ? (
        <QueryError title="Couldn't load your profile" error={query.error} />
      ) : (
        <>
          <AccountCard profile={query.data.profile} now={query.dataUpdatedAt} />
          <UserNotificationsCard />
          <Section
            title="Password"
            description="Changing it keeps this session and ends your others."
          >
            <ChangePasswordForm />
          </Section>
          <TwoFactorCard />
          <SSOCard />
          <ApiTokensCard permissions={query.data.profile.permissions} />
          <SessionsCard />
        </>
      )}
    </Page>
  )
}

function AccountCard({ profile, now }: { profile: Profile; now: number }) {
  const queryClient = useQueryClient()
  const [email, setEmail] = useState(profile.email)
  const save = useSaveMutation({
    mutationFn: () => saveEmail(email.trim()),
    onSuccess: (r) => {
      queryClient.setQueryData(["profile"], r)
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
    <Section
      title={
        <>
          {profile.username}
          <Badge variant="secondary">{roleLabel(profile.role)}</Badge>
        </>
      }
      description={
        <>
          {profile.lastLoginAt ? (
            <>
              Last signed in <TimeAgo iso={profile.lastLoginAt} now={now} />.
            </>
          ) : (
            "You haven't signed in before."
          )}
        </>
      }
    >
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
    </Section>
  )
}

function SessionsCard() {
  const queryClient = useQueryClient()
  const query = useQuery({ queryKey: ["sessions"], queryFn: ({ signal }) => fetchSessions(signal) })
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["sessions"] })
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
    <Section
      title="Sessions"
      description="Where you are signed in. End one you don't recognise or no longer use."
      action={
        <>
          <Button
            size="sm"
            variant="outline"
            disabled={others === 0 || endOthers.isPending}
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
        </>
      }
      className="gap-4"
    >
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isError ? (
        <QueryError title="Couldn't load your sessions" error={query.error} />
      ) : (
        <ResponsiveTable
          label="Sessions"
          rows={sessions}
          rowKey={(s) => String(s.id)}
          listRow={(s) => ({
            title: (
              <>
                {s.browser}
                {s.current && <span className="font-normal text-muted-foreground"> · this session</span>}
              </>
            ),
            value: <TimeAgo iso={s.lastSeenAt} now={query.dataUpdatedAt} />,
            detail: (
              <>
                <span className="font-mono">{s.clientIp || "—"}</span> · started <TimeAgo iso={s.createdAt} now={query.dataUpdatedAt} />
              </>
            ),
            ...opens(String(s.id), !s.current && endButton(s)),
          })}
          head={
            <TableRow>
              <TableHead>Browser</TableHead>
              <TableHead>Address</TableHead>
              <TableHead>Started</TableHead>
              <TableHead>Last seen</TableHead>
              <TableHead className="w-0"><span className="sr-only">Actions</span></TableHead>
            </TableRow>
          }
        >
          {sessions.map((s) => (
            <TableRow key={s.id}>
              <TableCell className="whitespace-nowrap font-medium">
                {s.browser}
                {s.current && (
                  <Badge variant="secondary" className="ml-2">
                    This session
                  </Badge>
                )}
              </TableCell>
              <TableCell className="font-mono text-ident">{s.clientIp || "—"}</TableCell>
              <TableCell className="whitespace-nowrap text-muted-foreground">
                <TimeAgo iso={s.createdAt} now={query.dataUpdatedAt} />
              </TableCell>
              <TableCell className="whitespace-nowrap text-muted-foreground">
                <TimeAgo iso={s.lastSeenAt} now={query.dataUpdatedAt} />
              </TableCell>
              <TableCell>
                {!s.current && endButton(s)}
              </TableCell>
            </TableRow>
          ))}
        </ResponsiveTable>
      )}
      <FormError error={end.error ?? endOthers.error} />
    </Section>
  )
}
