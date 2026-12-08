import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Bell, KeyRound, Plus, ShieldOff, Trash2, UserCheck, UserX } from "lucide-react"
import { useState, type FormEvent } from "react"

import { AuditHistoryLink } from "@/components/audit-log-card"
import { UserNotificationsSheet } from "@/components/user-notifications"
import { UserTokensSheet } from "@/components/user-tokens-sheet"
import { Field, FormActions, FormError, QueryError, SectionSkeleton, TimeAgo } from "@/components/page"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table"
import { fetchSession, type Role } from "@/lib/auth"
import { signInLabel } from "@/lib/sso"
import { fetchTwoFactorPolicy, requirements, resetTwoFactor, saveTwoFactorPolicy, type TwoFactorRequirement } from "@/lib/two-factor"
import {
  addUser,
  deleteUser,
  fetchUsers,
  generatePassword,
  resetPassword,
  roleLabel,
  roles,
  updateUser,
  type Account,
} from "@/lib/users"

/** A one-time password the admin has just set, shown once so they can pass it on. */
type Issued = { username: string; password: string }

/** Settings → Users: who can sign in, as what, and the one-time passwords for new people. */
export function UsersCard() {
  const queryClient = useQueryClient()
  const query = useQuery({ queryKey: ["users"], queryFn: ({ signal }) => fetchUsers(signal) })
  const me = useQuery({ queryKey: ["session"], queryFn: ({ signal }) => fetchSession(signal) }).data?.username
  const [form, setForm] = useState<"add" | Account | null>(null)
  const [issued, setIssued] = useState<Issued | null>(null)
  const [tokensOf, setTokensOf] = useState<Account | null>(null)
  const [notificationsOf, setNotificationsOf] = useState<Account | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ["users"] })

  const change = useMutation({
    mutationFn: ({ user, ...c }: { user: Account; role?: Role; disabled?: boolean }) => updateUser(user.id, c),
    onSuccess: refresh,
  })
  const remove = useMutation({ mutationFn: (user: Account) => deleteUser(user.id), onSuccess: refresh })
  const reset2fa = useMutation({ mutationFn: (user: Account) => resetTwoFactor(user.id), onSuccess: refresh })
  const users = query.data?.users ?? []

  return (
    <Card>
      <CardHeader>
        <CardTitle>Users</CardTitle>
        <CardDescription>
          Who can sign in to Flowmon. A new user gets a one-time password and chooses their own at first sign-in.
        </CardDescription>
        {form === null && (
          <CardAction>
            <Button size="sm" variant="outline" onClick={() => setForm("add")}>
              <Plus />
              Add user
            </Button>
          </CardAction>
        )}
      </CardHeader>
      <CardContent className="flex flex-col gap-4">
        {issued && (
          <Alert>
            <KeyRound />
            <AlertTitle>One-time password for {issued.username}</AlertTitle>
            <AlertDescription>
              <p>
                <code className="font-mono text-base break-all text-foreground select-all">{issued.password}</code>
              </p>
              <p>Give it to them now; it isn't shown again. They must change it when they sign in.</p>
            </AlertDescription>
          </Alert>
        )}
        {form === "add" && (
          <AddUserForm
            onDone={(i) => {
              setForm(null)
              if (i) setIssued(i)
            }}
          />
        )}
        {form !== null && form !== "add" && (
          <ResetPasswordForm
            key={form.id}
            user={form}
            onDone={(i) => {
              setForm(null)
              if (i) setIssued(i)
            }}
          />
        )}
        {query.isPending ? (
          <SectionSkeleton rows={3} />
        ) : query.isError ? (
          <QueryError title="Couldn't load the users" error={query.error} />
        ) : (
          <div className="overflow-x-auto rounded-lg border">
            <Table>
              <TableHeader>
                <TableRow>
                  <TableHead>User</TableHead>
                  <TableHead>Role</TableHead>
                  <TableHead>Sign-in</TableHead>
                  <TableHead>Last sign-in</TableHead>
                  <TableHead>API tokens</TableHead>
                  <TableHead>Status</TableHead>
                  <TableHead className="w-0" />
                </TableRow>
              </TableHeader>
              <TableBody>
                {users.map((u) => {
                  const self = u.username === me
                  return (
                    <TableRow key={u.id}>
                      <TableCell className="font-medium">
                        {u.username}
                        {self && <span className="ml-1.5 text-xs font-normal text-muted-foreground">(you)</span>}
                      </TableCell>
                      <TableCell>
                        <Select
                          value={u.role}
                          onValueChange={(role) => change.mutate({ user: u, role: role as Role })}
                          disabled={change.isPending}
                        >
                          <SelectTrigger size="sm" className="w-32" aria-label={`Role of ${u.username}`}>
                            <SelectValue>{roleLabel(u.role)}</SelectValue>
                          </SelectTrigger>
                          <SelectContent>
                            {roles.map((r) => (
                              <SelectItem key={r.value} value={r.value}>
                                {r.label}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </TableCell>
                      <TableCell className="text-muted-foreground">{signInLabel(u.signIn)}</TableCell>
                      <TableCell className="whitespace-nowrap text-muted-foreground">
                        {u.lastLoginAt ? <TimeAgo iso={u.lastLoginAt} now={query.dataUpdatedAt} /> : "Never"}
                      </TableCell>
                      <TableCell>
                        {u.tokenCount > 0 ? (
                          <Button
                            size="sm"
                            variant="link"
                            className="h-auto p-0"
                            aria-label={`Show the API tokens of ${u.username}`}
                            onClick={() => setTokensOf(u)}
                          >
                            {u.tokenCount}
                          </Button>
                        ) : (
                          <span className="text-muted-foreground">0</span>
                        )}
                      </TableCell>
                      <TableCell>
                        <div className="flex flex-wrap gap-1">
                          <Badge variant={u.disabled ? "destructive" : "secondary"}>{u.disabled ? "Disabled" : "Active"}</Badge>
                          {u.mustChangePassword && <Badge variant="warning">Must change password</Badge>}
                          {u.twoFactor && <Badge variant="secondary">2FA</Badge>}
                        </div>
                      </TableCell>
                      <TableCell>
                        <div className="flex items-center justify-end gap-1">
                          <AuditHistoryLink filter={{ user: u.username }} label="History" className="h-7" />
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label={`Notifications of ${u.username}`}
                            title="Notifications"
                            onClick={() => setNotificationsOf(u)}
                          >
                            <Bell />
                          </Button>
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label={`${u.disabled ? "Enable" : "Disable"} ${u.username}`}
                            title={u.disabled ? "Enable" : "Disable"}
                            disabled={change.isPending}
                            onClick={() => change.mutate({ user: u, disabled: !u.disabled })}
                          >
                            {u.disabled ? <UserCheck /> : <UserX />}
                          </Button>
                          {u.twoFactor && (
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`Reset two-factor sign-in of ${u.username}`}
                              title="Reset two-factor sign-in"
                              disabled={reset2fa.isPending}
                              onClick={() => {
                                if (
                                  confirm(
                                    `Turn off two-factor sign-in for ${u.username}? Their recovery codes stop working and they are signed out. Use this when they lost their phone and codes.`,
                                  )
                                )
                                  reset2fa.mutate(u)
                              }}
                            >
                              <ShieldOff />
                            </Button>
                          )}
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            aria-label={`Reset the password of ${u.username}`}
                            title="Reset password"
                            onClick={() => setForm(u)}
                          >
                            <KeyRound />
                          </Button>
                          {!self && (
                            <Button
                              size="icon-sm"
                              variant="ghost"
                              aria-label={`Delete ${u.username}`}
                              title="Delete"
                              disabled={remove.isPending}
                              onClick={() => {
                                if (confirm(`Delete ${u.username}? They are signed out and can't sign in again.`)) remove.mutate(u)
                              }}
                            >
                              <Trash2 />
                            </Button>
                          )}
                        </div>
                      </TableCell>
                    </TableRow>
                  )
                })}
              </TableBody>
            </Table>
          </div>
        )}
        <FormError error={change.error ?? remove.error ?? reset2fa.error} />
        <TwoFactorPolicy />
        <UserTokensSheet user={tokensOf} onClose={() => setTokensOf(null)} />
        {notificationsOf && (
          <UserNotificationsSheet
            key={notificationsOf.id}
            userId={notificationsOf.id}
            username={notificationsOf.username}
            onClose={() => setNotificationsOf(null)}
          />
        )}
        <dl className="grid gap-x-6 gap-y-1 text-xs text-muted-foreground sm:grid-cols-3">
          {roles.map((r) => (
            <div key={r.value}>
              <dt className="inline font-medium text-foreground">{r.label}: </dt>
              <dd className="inline">{r.detail}</dd>
            </div>
          ))}
        </dl>
      </CardContent>
    </Card>
  )
}

/** Who must sign in with a second factor. Accounts that sign in only through single sign-on are never asked. */
function TwoFactorPolicy() {
  const queryClient = useQueryClient()
  const query = useQuery({ queryKey: ["two-factor-policy"], queryFn: ({ signal }) => fetchTwoFactorPolicy(signal) })
  const save = useMutation({
    mutationFn: (value: TwoFactorRequirement) => saveTwoFactorPolicy(value),
    onSuccess: (r) => {
      queryClient.setQueryData(["two-factor-policy"], r)
      void queryClient.invalidateQueries({ queryKey: ["session"] })
    },
  })
  if (!query.data) return null
  return (
    <div className="flex flex-col gap-2 rounded-lg border p-4 sm:flex-row sm:items-center sm:justify-between">
      <div className="text-sm">
        <p className="font-medium">Require two-factor sign-in for</p>
        <p className="text-muted-foreground">
          Someone it covers who hasn't set it up is sent to do so after their password. Single sign-on accounts use their
          provider's second factor.
        </p>
      </div>
      <Select value={query.data.require} onValueChange={(v) => save.mutate(v as TwoFactorRequirement)} disabled={save.isPending || !query.data.available}>
        <SelectTrigger className="w-full sm:w-56" aria-label="Who must use two-factor sign-in">
          <SelectValue>{requirements.find((r) => r.value === query.data.require)?.label}</SelectValue>
        </SelectTrigger>
        <SelectContent>
          {requirements.map((r) => (
            <SelectItem key={r.value} value={r.value}>
              {r.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
      {save.error && <FormError error={save.error} />}
    </div>
  )
}

function AddUserForm({ onDone }: { onDone: (issued?: Issued) => void }) {
  const queryClient = useQueryClient()
  const [username, setUsername] = useState("")
  const [role, setRole] = useState<Role>("viewer")
  const [password, setPassword] = useState(() => generatePassword())
  const save = useMutation({
    mutationFn: () => addUser({ username: username.trim(), role, password }),
    onSuccess: async (r) => {
      await queryClient.invalidateQueries({ queryKey: ["users"] })
      onDone({ username: r.user.username, password })
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }
  return (
    <form onSubmit={submit} className="flex flex-col gap-4 rounded-lg border p-4">
      <div className="grid gap-4 sm:grid-cols-[1fr_10rem_1fr]">
        <Field id="new-username" label="Username" hint="Letters, digits, dots, dashes and underscores.">
          <Input
            id="new-username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            maxLength={64}
            autoComplete="off"
            autoFocus
            required
          />
        </Field>
        <Field id="new-role" label="Role">
          <Select value={role} onValueChange={(v) => setRole(v as Role)}>
            <SelectTrigger id="new-role" className="w-full">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {roles.map((r) => (
                <SelectItem key={r.value} value={r.value}>
                  {r.label}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        <OneTimePasswordField id="new-one-time" value={password} onChange={setPassword} />
      </div>
      <FormError error={save.error} />
      <FormActions>
        <Button type="button" size="sm" variant="ghost" onClick={() => onDone()}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={save.isPending || !username.trim()}>
          Add user
        </Button>
      </FormActions>
    </form>
  )
}

function ResetPasswordForm({ user, onDone }: { user: Account; onDone: (issued?: Issued) => void }) {
  const queryClient = useQueryClient()
  const [password, setPassword] = useState(() => generatePassword())
  const save = useMutation({
    mutationFn: () => resetPassword(user.id, password),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: ["users"] })
      onDone({ username: user.username, password })
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    save.mutate()
  }
  return (
    <form onSubmit={submit} className="flex flex-col gap-4 rounded-lg border p-4">
      <OneTimePasswordField id="reset-one-time" value={password} onChange={setPassword} />
      <p className="text-xs text-muted-foreground">
        {user.username} is signed out everywhere and must change this password at their next sign-in.
      </p>
      <FormError error={save.error} />
      <FormActions>
        <Button type="button" size="sm" variant="ghost" onClick={() => onDone()}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={save.isPending}>
          Reset password for {user.username}
        </Button>
      </FormActions>
    </form>
  )
}

function OneTimePasswordField({ id, value, onChange }: { id: string; value: string; onChange: (v: string) => void }) {
  return (
    <Field id={id} label="One-time password" hint="At least 10 characters. They change it at first sign-in.">
      <div className="flex gap-2">
        <Input
          id={id}
          className="font-mono"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          required
        />
        <Button type="button" size="sm" variant="outline" onClick={() => onChange(generatePassword())}>
          Generate
        </Button>
      </div>
    </Field>
  )
}
