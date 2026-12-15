import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useState, type FormEvent } from "react"

import { ApiTokensCard } from "@/components/api-tokens-card"
import { ChangePasswordForm } from "@/components/change-password-form"
import { SSOCard } from "@/components/sso-card"
import { TwoFactorCard } from "@/components/two-factor-card"
import { UserNotificationsCard } from "@/components/user-notifications"
import { Field, FormActions, FormError, Page, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { endOtherSessions, endSession, fetchProfile, fetchSessions, roleLabel, saveEmail, type Profile } from "@/lib/users"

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
          <Card>
            <CardHeader>
              <CardTitle>Password</CardTitle>
              <CardDescription>Changing it keeps this session and ends your others.</CardDescription>
            </CardHeader>
            <CardContent>
              <ChangePasswordForm />
            </CardContent>
          </Card>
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
  const save = useMutation({
    mutationFn: () => saveEmail(email.trim()),
    onSuccess: (r) => {
      queryClient.setQueryData(["profile"], r)
      setEmail(r.profile.email)
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }
  const changed = email.trim() !== profile.email
  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          {profile.username}
          <Badge variant="secondary">{roleLabel(profile.role)}</Badge>
        </CardTitle>
        <CardDescription>
          {profile.lastLoginAt ? (
            <>
              Last signed in <TimeAgo iso={profile.lastLoginAt} now={now} />.
            </>
          ) : (
            "You haven't signed in before."
          )}
        </CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <Field id="profile-email" label="Email address" hint="Optional. Flowmon uses it for notifications you choose to get.">
            <Input
              id="profile-email"
              type="email"
              autoComplete="email"
              value={email}
              onChange={(e) => {
                save.reset()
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
      </CardContent>
    </Card>
  )
}

function SessionsCard() {
  const queryClient = useQueryClient()
  const query = useQuery({ queryKey: ["sessions"], queryFn: ({ signal }) => fetchSessions(signal) })
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["sessions"] })
  const end = useMutation({ mutationFn: endSession, onSuccess: refresh })
  const endOthers = useMutation({ mutationFn: endOtherSessions, onSuccess: refresh })
  const sessions = query.data?.sessions ?? []
  const others = sessions.filter((s) => !s.current).length

  return (
    <Card>
      <CardHeader>
        <CardTitle>Sessions</CardTitle>
        <CardDescription>Where you are signed in. End one you don't recognise or no longer use.</CardDescription>
        <CardAction>
          <Button
            size="sm"
            variant="outline"
            disabled={others === 0 || endOthers.isPending}
            onClick={() => endOthers.mutate()}
          >
            End all other sessions
          </Button>
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {query.isPending ? (
          <SectionSkeleton rows={2} />
        ) : query.isError ? (
          <QueryError title="Couldn't load your sessions" error={query.error} />
        ) : (
          <div className="overflow-x-auto rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>Browser</TableHead>
                  <TableHead>Address</TableHead>
                  <TableHead>Started</TableHead>
                  <TableHead>Last seen</TableHead>
                  <TableHead className="w-0" />
                </TableRow>
              </TableHeader>
              <TableBody>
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
                      {!s.current && (
                        <Button size="sm" variant="ghost" disabled={end.isPending} onClick={() => end.mutate(s.id)}>
                          End
                        </Button>
                      )}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        )}
        <FormError error={end.error ?? endOthers.error} />
      </CardContent>
    </Card>
  )
}
