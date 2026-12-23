import { useQuery, useQueryClient } from "@tanstack/react-query"
import { Bell, KeyRound, ShieldOff, Trash2, UserCheck, UserX } from "lucide-react"
import { useState, type FormEvent } from "react"

import { AddButton } from "@/components/add-button"
import { AuditHistoryLink } from "@/components/audit-log-card"
import { Link } from "@/components/link"
import { UserNotificationsSheet } from "@/components/user-notifications"
import { UserTokensSheet } from "@/components/user-tokens-sheet"
import { Field, FormActions, FormError, QueryError, Section, SectionSkeleton, TimeAgo } from "@/components/page"
import { RefreshError } from "@/components/refresh-error"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { ResponsiveTable } from "@/components/responsive-table"
import { LG } from "@/hooks/use-min-width"
import { useOpenRows } from "@/hooks/use-open-rows"
import { useConfirm } from "@/hooks/use-confirm"
import { type Role } from "@/lib/auth"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { useSaveMutation } from "@/lib/query-client"
import { signInLabel } from "@/lib/sso"
import { requirements, resetTwoFactor, saveTwoFactorPolicy, type TwoFactorRequirement } from "@/lib/two-factor"
import {
  addUser,
  deleteUser,
  generatePassword,
  resetPassword,
  roleLabel,
  roles,
  updateUser,
  type Account,
} from "@/lib/users"
import { roots, sessionQuery, twoFactorPolicyQuery, usersQuery } from "@/lib/queries"

/** A one-time password the admin has just set, shown once so they can pass it on. */
type Issued = { username: string; password: string }

/** Settings → Users: who can sign in, as what, and the one-time passwords for new people. */
export function UsersCard() {
  const opens = useOpenRows()
  const queryClient = useQueryClient()
  const query = useQuery(usersQuery())
  const me = useQuery(sessionQuery()).data?.username
  const [form, setForm] = useState<"add" | Account | null>(null)
  const [issued, setIssued] = useState<Issued | null>(null)
  const [tokensOf, setTokensOf] = useState<Account | null>(null)
  const [notificationsOf, setNotificationsOf] = useState<Account | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: roots.users })

  const change = useSaveMutation({
    mutationFn: ({ user, ...c }: { user: Account; role?: Role; disabled?: boolean }) => updateUser(user.id, c),
    onSuccess: refresh,
  }, {
    // The server ends a user's sessions when their role or their disabled flag changes.
    success: ({ user, role, disabled }) =>
      role ? `${user.username} is now ${role} and signed out.` : disabled ? `${user.username} disabled and signed out.` : `${user.username} enabled.`,
    undone: ({ user, role, disabled }) =>
      role
        ? `${user.username} is ${user.role} again and can sign in again.`
        : disabled
          ? `${user.username} can sign in again.`
          : `${user.username} disabled and signed out.`,
    undo: async ({ user, role, disabled }) => {
      await updateUser(user.id, role ? { role: user.role } : { disabled: !disabled })
      await refresh()
    },
    failed: "Couldn't change the user",
  })
  const remove = useSaveMutation({
    mutationFn: (user: Account) => deleteUser(user.id),
    onSuccess: refresh,
  }, { success: (u) => `${u.username} deleted.`, failed: "Couldn't delete the user" })
  const reset2fa = useSaveMutation({
    mutationFn: (user: Account) => resetTwoFactor(user.id),
    onSuccess: refresh,
  }, {
    success: (u) => `Two-factor sign-in turned off for ${u.username}.`,
    failed: "Couldn't turn off two-factor sign-in",
  })
  const confirm = useConfirm()
  const users = query.data?.users ?? []

  // The cells a table row and a phone's opened row share.
  const roleSelect = (u: Account) => (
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
  )
  const tokens = (u: Account) =>
    u.tokenCount > 0 ? (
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
    )
  const status = (u: Account) => (
    <div className="flex flex-wrap gap-1">
      <Badge variant={u.disabled ? "destructive" : "secondary"}>{u.disabled ? "Disabled" : "Active"}</Badge>
      {u.mustChangePassword && <Badge variant="warning">Must change password</Badge>}
      {u.twoFactor && <Badge variant="secondary">2FA</Badge>}
    </div>
  )
  const actions = (u: Account, self: boolean) => (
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
          onClick={async () => {
            const ok = await confirm({
              title: `Turn off two-factor sign-in for ${u.username}?`,
              body: (
                <p>
                  Their recovery codes stop working and they are signed out. Use this when they lost their phone and codes. They can set it up again.
                </p>
              ),
              confirmLabel: "Turn off two-factor",
              destructive: true,
            })
            if (ok) reset2fa.mutate(u)
          }}
        >
          <ShieldOff />
        </Button>
      )}
      {self ? (
        // A reset ends every session of the user, so your own would take the one-time password with it.
        <Button asChild size="icon-sm" variant="ghost" title="Change your password on your Profile">
          <Link to="/profile#password" aria-label="Change your password on your Profile">
            <KeyRound />
          </Link>
        </Button>
      ) : (
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label={`Reset the password of ${u.username}`}
          title="Reset password"
          onClick={() => setForm(u)}
        >
          <KeyRound />
        </Button>
      )}
      {!self && (
        <Button
          size="icon-sm"
          variant="ghost"
          aria-label={`Delete ${u.username}`}
          title="Delete"
          disabled={remove.isPending}
          onClick={async () => {
            const ok = await confirm({
              title: `Delete ${u.username}?`,
              body: <p>
                  They are signed out and can't sign in again. Their API tokens, notification settings, personal Channels and
                  Overview layout are deleted with them. Adding them again gives access back, not those.
                </p>,
              confirmLabel: `Delete ${u.username}`,
              destructive: true,
            })
            if (ok) remove.mutate(u)
          }}
        >
          <Trash2 />
        </Button>
      )}
    </div>
  )
  return (
    // The page's own title says Users, so the section has none.
    <Section
      hintLabel="Users"
      description="Who can sign in to Flowmon."
      hint="A new user gets a one-time password and chooses their own at first sign-in."
      action={form === null && (
        <AddButton noun="user" onClick={() => setForm("add")} />
      )}
      className="gap-4"
    >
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
        <Section sub title="Add user">
          <AddUserForm
            onDone={(i) => {
              setForm(null)
              if (i) setIssued(i)
            }}
          />
        </Section>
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
      <RefreshError what="the users" query={query} />
      {query.isPending ? (
        <SectionSkeleton rows={3} />
      ) : query.isLoadingError ? (
        <QueryError title="Couldn't load the users" error={query.error} />
      ) : (
        <ResponsiveTable
          listBelow={LG}
          label="Users"
          rows={users}
          rowKey={(u) => String(u.id)}
          columns={[
            {
              id: "user",
              header: "User",
              className: "font-medium",
              cell: (u) => (
                <>
                  {u.username}
                  {u.username === me && <span className="ml-1.5 text-xs font-normal text-muted-foreground">(you)</span>}
                </>
              ),
              phone: "title",
            },
            {
              id: "state",
              header: "Status",
              desktop: false,
              cell: (u) => (
                <>
                  {u.disabled ? "Disabled" : "Active"}
                  {u.twoFactor && " · 2FA"}
                </>
              ),
              phone: "detail",
            },
            { id: "role", header: "Role", cell: (u) => roleSelect(u), phone: { slot: "value", cell: (u) => roleLabel(u.role) } },
            { id: "sign-in", header: "Sign-in", className: "text-muted-foreground", cell: (u) => signInLabel(u.signIn), phone: "detail" },
            {
              id: "last",
              header: "Last sign-in",
              className: "whitespace-nowrap text-muted-foreground",
              cell: (u) => (u.lastLoginAt ? <TimeAgo iso={u.lastLoginAt} now={query.dataUpdatedAt} /> : "Never"),
              phone: {
                slot: "detail",
                cell: (u) => <>last {u.lastLoginAt ? <TimeAgo iso={u.lastLoginAt} now={query.dataUpdatedAt} /> : "never"}</>,
              },
            },
            {
              id: "tokens",
              header: "API tokens",
              cell: (u) => tokens(u),
              phone: { slot: "detail", cell: (u) => `${u.tokenCount} API token${u.tokenCount === 1 ? "" : "s"}` },
            },
            { id: "status", header: "Status", cell: (u) => status(u), phone: "hidden" },
            { id: "actions", header: <span className="sr-only">Actions</span>, th: { className: "w-0" }, cell: (u) => actions(u, u.username === me), phone: "hidden" },
          ]}
          open={(u) =>
            opens(
              String(u.id),
              <div className="flex flex-col gap-3">
                {u.mustChangePassword && <Badge variant="warning" className="self-start">Must change password</Badge>}
                <div className="flex items-center justify-between gap-2">
                  {roleSelect(u)}
                  {u.tokenCount > 0 && (
                    <Button size="sm" variant="link" className="h-auto p-0" onClick={() => setTokensOf(u)}>
                      Show its API tokens
                    </Button>
                  )}
                </div>
                <div className="-ml-2">{actions(u, u.username === me)}</div>
              </div>,
            )
          }
        />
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
    </Section>
  )
}

/** Who must sign in with a second factor. Accounts that sign in only through single sign-on are never asked. */
function TwoFactorPolicy() {
  const queryClient = useQueryClient()
  const query = useQuery(twoFactorPolicyQuery())
  const save = useSaveMutation({
    mutationFn: (value: TwoFactorRequirement) => saveTwoFactorPolicy(value),
    onSuccess: (r) => {
      queryClient.setQueryData(twoFactorPolicyQuery().queryKey, r)
      void queryClient.invalidateQueries({ queryKey: roots.session })
    },
  }, { success: "Two-factor requirement saved.", failed: "Couldn't save the two-factor requirement", show: "two-factor-policy" })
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
        <SelectTrigger id="two-factor-policy" className="w-full sm:w-56" aria-label="Who must use two-factor sign-in">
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
  const save = useSaveMutation({
    mutationFn: () => addUser({ username: username.trim(), role, password }),
    onSuccess: async (r) => {
      await queryClient.invalidateQueries({ queryKey: roots.users })
      onDone({ username: r.user.username, password })
    },
  }, { success: "User added.", failed: "Couldn't add the user" })
  const { errors, check, clear } = useFieldErrors({ username: "new-username", password: "new-one-time" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = {
      username: missing(username, "Enter a username."),
      password: missing(password, "Enter a one-time password, or Generate one."),
    }
    if (check(found)) save.mutate()
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="grid gap-4 sm:grid-cols-[1fr_10rem_1fr]">
        <Field id="new-username" label="Username" error={errors.username} hint="Letters, digits, dots, dashes and underscores.">
          <Input
            id="new-username"
            {...invalid("new-username", errors.username)}
            value={username}
            onChange={(e) => {
              clear("username")
              setUsername(e.target.value)
            }}
            maxLength={64}
            autoComplete="off"
            autoFocus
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
        <OneTimePasswordField
          id="new-one-time"
          value={password}
          error={errors.password}
          onChange={(v) => {
            clear("password")
            setPassword(v)
          }}
        />
      </div>
      <FormError error={save.error} />
      <FormActions>
        <Button type="button" size="sm" variant="ghost" onClick={() => onDone()}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={save.isPending}>
          Add user
        </Button>
      </FormActions>
    </form>
  )
}

function ResetPasswordForm({ user, onDone }: { user: Account; onDone: (issued?: Issued) => void }) {
  const queryClient = useQueryClient()
  const [password, setPassword] = useState(() => generatePassword())
  const save = useSaveMutation({
    mutationFn: () => resetPassword(user.id, password),
    onSuccess: async () => {
      await queryClient.invalidateQueries({ queryKey: roots.users })
      onDone({ username: user.username, password })
    },
  }, { success: `Password of ${user.username} reset.`, failed: "Couldn't reset the password" })
  const { errors, check, clear } = useFieldErrors({ password: "reset-one-time" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (check({ password: missing(password, "Enter a one-time password, or Generate one.") })) save.mutate()
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <OneTimePasswordField
        id="reset-one-time"
        value={password}
        error={errors.password}
        onChange={(v) => {
          clear("password")
          setPassword(v)
        }}
      />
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

function OneTimePasswordField({
  id,
  value,
  error,
  onChange,
}: {
  id: string
  value: string
  error?: string
  onChange: (v: string) => void
}) {
  return (
    <Field id={id} label="One-time password" error={error} hint="At least 10 characters. They change it at first sign-in.">
      <div className="flex gap-2">
        <Input
          id={id}
          {...invalid(id, error)}
          className="font-mono"
          value={value}
          onChange={(e) => onChange(e.target.value)}
          autoComplete="off"
          spellCheck={false}
        />
        <Button type="button" size="sm" variant="outline" onClick={() => onChange(generatePassword())}>
          Generate
        </Button>
      </div>
    </Field>
  )
}
