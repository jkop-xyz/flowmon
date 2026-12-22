import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { AlertTriangle, CheckCircle2, KeyRound } from "lucide-react"
import { useEffect, useRef, useState, type FormEvent, type ReactNode } from "react"

import { ChoiceHint, ChoiceTitle, Field, FormActions, FormError, Logo } from "@/components/page"
import { choiceNaming } from "@/lib/choice"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { RadioGroup, RadioGroupItem } from "@/components/ui/radio-group"
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select"
import { useLogout } from "@/hooks/use-logout"
import { ChangePasswordForm } from "@/components/change-password-form"
import { TwoFactorSetup } from "@/components/two-factor-card"
import { ApiError } from "@/lib/api"
import { invalid, missing, useFieldErrors } from "@/lib/field-errors"
import { completeLogin } from "@/lib/two-factor"
import { fetchSignInMethods, ssoErrorMessage, ssoStartPath } from "@/lib/sso"
import { configureDatabase, createAdmin, login, testDatabase, type DatabaseChoice, type SetupStatus } from "@/lib/auth"

/** A screen outside the app: its card's heading is the page's h1 and names the browser tab. */
function Screen({ children }: { children: ReactNode }) {
  const main = useRef<HTMLElement>(null)
  useEffect(() => {
    const heading = main.current?.querySelector("h1")?.textContent ?? "Sign in"
    document.title = heading.includes("Flowmon") ? heading : `${heading} · Flowmon`
  }, [])
  return (
    <main ref={main} className="flex min-h-svh flex-col items-center justify-center gap-6 p-4">
      <div className="flex items-center gap-2 text-lg font-semibold">
        <Logo />
        Flowmon
      </div>
      {children}
    </main>
  )
}

/** The password step, then, for an account with two-factor sign-in, the code step. */
export function LoginPage() {
  const [username, setUsername] = useState("")
  // Set once the password is right and the account asks for a second factor.
  const [challenge, setChallenge] = useState<string | null>(null)
  if (challenge) {
    return <SecondFactorPage username={username} challenge={challenge} onRestart={() => setChallenge(null)} />
  }
  return <PasswordPage username={username} onUsername={setUsername} onSecondFactor={setChallenge} />
}

function PasswordPage({
  username,
  onUsername: setUsername,
  onSecondFactor,
}: {
  username: string
  onUsername: (v: string) => void
  onSecondFactor: (challenge: string) => void
}) {
  const queryClient = useQueryClient()
  const [password, setPassword] = useState("")
  const mutation = useMutation({
    mutationFn: () => login(username, password),
    onSuccess: (r) => {
      setPassword("")
      if (r.twoFactor) onSecondFactor(r.twoFactor.challenge)
      else void queryClient.invalidateQueries()
    },
  })
  const { errors, check, clear } = useFieldErrors({ username: "username", password: "password" })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const found = { username: missing(username, "Enter your username."), password: missing(password, "Enter your password.") }
    if (check(found)) mutation.mutate()
  }
  const methods = useQuery({ queryKey: ["sign-in-methods"], queryFn: ({ signal }) => fetchSignInMethods(signal), retry: false })
  const sso = methods.data?.sso
  // Single sign-on sends the browser back here with the code of what went wrong.
  const ssoError = ssoErrorMessage(new URLSearchParams(window.location.search).get("sso_error"))

  return (
    <Screen>
      <Card className="w-full max-w-sm">
        <form onSubmit={submit} noValidate>
          <CardHeader>
            <CardTitle as="h1">Log in</CardTitle>
            <CardDescription>Use the account created during setup.</CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4 py-6">
            <Field id="username" label="Username" error={errors.username}>
              <Input
                id="username"
                {...invalid("username", errors.username)}
                autoComplete="username"
                value={username}
                onChange={(e) => {
                  clear("username")
                  setUsername(e.target.value)
                }}
                autoFocus
              />
            </Field>
            <Field id="password" label="Password" error={errors.password}>
              <Input
                id="password"
                {...invalid("password", errors.password)}
                type="password"
                autoComplete="current-password"
                value={password}
                onChange={(e) => {
                  clear("password")
                  setPassword(e.target.value)
                }}
              />
            </Field>
            <FormError error={mutation.error} />
            {ssoError && !mutation.error && <p className="text-sm text-destructive">{ssoError}</p>}
            <Button type="submit" className="w-full" disabled={mutation.isPending}>
              {mutation.isPending ? "Logging in…" : "Log in"}
            </Button>
            {sso?.enabled && (
              <Button asChild variant="outline" className="w-full">
                <a href={ssoStartPath}>{sso.label || "Sign in with SSO"}</a>
              </Button>
            )}
            <p className="text-xs text-muted-foreground">
              Forgot the password? Run <code className="font-mono">flowmon admin reset-password &lt;username&gt;</code>{" "}
              where Flowmon runs.
            </p>
          </CardContent>
        </form>
      </Card>
    </Screen>
  )
}

/** The second step of signing in: a code from the authenticator app, or a recovery code. */
function SecondFactorPage({ username, challenge, onRestart }: { username: string; challenge: string; onRestart: () => void }) {
  const queryClient = useQueryClient()
  const [code, setCode] = useState("")
  const mutation = useMutation({
    mutationFn: () => completeLogin(challenge, code),
    onSuccess: () => queryClient.invalidateQueries(),
    onError: (e) => {
      // The pending sign-in is gone (it timed out or took too many wrong codes): start again.
      if (e instanceof ApiError && e.status === 410) onRestart()
      else setCode("")
    },
  })
  const submit = (e: FormEvent) => {
    e.preventDefault()
    mutation.mutate()
  }
  return (
    <Screen>
      <Card className="w-full max-w-sm">
        <form onSubmit={submit} noValidate>
          <CardHeader>
            <CardTitle as="h1">Two-factor sign-in</CardTitle>
            <CardDescription>
              {username}, enter the 6-digit code from your authenticator app. Lost your phone? Use one of your recovery
              codes instead.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4 py-6">
            <Field id="second-factor" label="Code or recovery code">
              <Input
                id="second-factor"
                autoComplete="one-time-code"
                className="font-mono tracking-wider"
                value={code}
                onChange={(e) => {
                  mutation.reset()
                  setCode(e.target.value)
                }}
                autoFocus
                spellCheck={false}
              />
            </Field>
            <FormError error={mutation.error} />
            <Button type="submit" className="w-full" disabled={mutation.isPending || code.trim() === ""}>
              {mutation.isPending ? "Checking…" : "Verify"}
            </Button>
            <Button type="button" variant="ghost" size="sm" onClick={onRestart}>
              Back to the password
            </Button>
          </CardContent>
        </form>
      </Card>
    </Screen>
  )
}

/** An admin requires two-factor sign-in: set it up before anything else. */
export function SetUpTwoFactorPage({ username }: { username: string }) {
  const queryClient = useQueryClient()
  const out = useLogout()
  return (
    <Screen>
      <Card className="w-full max-w-lg">
        <CardHeader>
          <CardTitle as="h1">Set up two-factor sign-in</CardTitle>
          <CardDescription>
            {username}, an admin requires a code from an authenticator app as well as your password. Set it up to continue.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <TwoFactorSetup onDone={() => void queryClient.invalidateQueries()} />
          <Button variant="ghost" size="sm" onClick={() => out.mutate()}>
            Log out instead
          </Button>
        </CardContent>
      </Card>
    </Screen>
  )
}

/** After signing in with a one-time password: choose your own before anything else. */
export function ChangePasswordPage({ username }: { username: string }) {
  const out = useLogout()
  return (
    <Screen>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle as="h1">Choose a new password</CardTitle>
          <CardDescription>
            {username}, you signed in with a one-time password. Choose your own to continue.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-4">
          <ChangePasswordForm size="default" />
          <Button variant="ghost" size="sm" onClick={() => out.mutate()}>
            Log out instead
          </Button>
        </CardContent>
      </Card>
    </Screen>
  )
}

type PostgresFields =Extract<DatabaseChoice, { driver: "postgres" }>

const emptyPostgres: PostgresFields = {
  driver: "postgres",
  host: "",
  port: 5432,
  database: "flowmon",
  user: "flowmon",
  password: "",
  schema: "flowmon",
  sslMode: "prefer",
}

export function SetupPage({ status }: { status: SetupStatus }) {
  const [token, setToken] = useState("")
  return (
    <Screen>
      <Card className="w-full max-w-lg">
        <CardHeader>
          <CardTitle as="h1">Set up Flowmon</CardTitle>
          <CardDescription>
            Step {status.step === "database" ? "1" : "2"} of 2:{" "}
            {status.step === "database" ? "where Flowmon keeps accounts and settings" : "create the admin account"}.
          </CardDescription>
        </CardHeader>
        <CardContent className="flex flex-col gap-6">
          <Field
            id="token"
            label="Setup token"
            hint={
              <>
                Printed in Flowmon's logs when it starts, e.g. <code className="font-mono">docker logs flowmon</code>.
                It proves you run this server.
              </>
            }
          >
            <div className="relative">
              <KeyRound className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
              <Input
                id="token"
                className="pl-9 font-mono"
                placeholder="XXXXXX-XXXXXX-XXXXXX-XXXXXX"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                autoComplete="off"
                spellCheck={false}
              />
            </div>
          </Field>
          {status.step === "database" ? <DatabaseStep status={status} token={token} /> : <AdminStep token={token} />}
        </CardContent>
      </Card>
    </Screen>
  )
}

function DatabaseStep({ status, token }: { status: SetupStatus; token: string }) {
  const queryClient = useQueryClient()
  const [driver, setDriver] = useState<"sqlite" | "postgres">("sqlite")
  const [pg, setPg] = useState<PostgresFields>(emptyPostgres)
  const choice: DatabaseChoice = driver === "sqlite" ? { driver: "sqlite" } : pg

  const test = useMutation({ mutationFn: () => testDatabase(token, choice) })
  const save = useMutation({
    mutationFn: () => configureDatabase(token, choice),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["setup"] }),
  })
  const { errors, check, clear } = useFieldErrors({ host: "pg-host", port: "pg-port", database: "pg-database", user: "pg-user" })
  const set = (field: keyof PostgresFields) => (e: React.ChangeEvent<HTMLInputElement>) => {
    test.reset()
    if (field in errors) clear(field as "host")
    setPg({ ...pg, [field]: field === "port" ? Number(e.target.value) : e.target.value })
  }

  if (status.databaseLocked) {
    return (
      <Alert variant={status.databaseUnavailable ? "destructive" : "default"}>
        <AlertTriangle />
        <AlertTitle>The database is set by FLOWMON_DATABASE_URL</AlertTitle>
        <AlertDescription>
          {status.databaseUnavailable
            ? "Flowmon can't reach it and keeps retrying every 30 seconds. Check the URL and the database server, then reload this page."
            : "Reload this page once Flowmon has connected."}
        </AlertDescription>
      </Alert>
    )
  }

  return (
    <form
      noValidate
      className="flex flex-col gap-6"
      onSubmit={(e) => {
        e.preventDefault()
        const bad = (value: string, message: string) => driver === "postgres" && missing(value, message)
        const found = {
          host: bad(pg.host, "Enter the database host."),
          port: driver === "postgres" && !(Number.isInteger(pg.port) && pg.port >= 1 && pg.port <= 65535) && "Enter a port from 1 to 65535.",
          database: bad(pg.database, "Enter the database name."),
          user: bad(pg.user, "Enter the database user."),
        }
        if (check(found)) save.mutate()
      }}
    >
      {status.databaseUnavailable && (
        <Alert variant="destructive">
          <AlertTriangle />
          <AlertDescription>
            A database was configured before but can't be reached. Choosing again replaces that choice.
          </AlertDescription>
        </Alert>
      )}
      <RadioGroup
        value={driver}
        onValueChange={(v) => setDriver(v as "sqlite" | "postgres")}
        className="grid gap-3 sm:grid-cols-2"
      >
        <Label
          htmlFor="db-sqlite"
          className="flex cursor-pointer items-start gap-3 rounded-lg border p-3 has-[[data-state=checked]]:border-primary"
        >
          <RadioGroupItem id="db-sqlite" value="sqlite" className="mt-0.5" {...choiceNaming("db-sqlite")} />
          <span className="flex flex-col gap-1">
            <span className="font-medium">
              <ChoiceTitle id="db-sqlite">Built-in (SQLite)</ChoiceTitle>
            </span>
            <ChoiceHint id="db-sqlite" className="font-normal">
              Stored in the data volume. Nothing to set up.
            </ChoiceHint>
          </span>
        </Label>
        <Label
          htmlFor="db-postgres"
          className="flex cursor-pointer items-start gap-3 rounded-lg border p-3 has-[[data-state=checked]]:border-primary"
        >
          <RadioGroupItem id="db-postgres" value="postgres" className="mt-0.5" {...choiceNaming("db-postgres")} />
          <span className="flex flex-col gap-1">
            <span className="font-medium">
              <ChoiceTitle id="db-postgres">PostgreSQL</ChoiceTitle>
            </span>
            <ChoiceHint id="db-postgres" className="font-normal">
              Your existing server, backed up with the rest.
            </ChoiceHint>
          </span>
        </Label>
      </RadioGroup>

      {driver === "postgres" && (
        <div className="grid gap-4 sm:grid-cols-6">
          <div className="sm:col-span-4">
            <Field id="pg-host" label="Host" error={errors.host}>
              <Input id="pg-host" {...invalid("pg-host", errors.host)} value={pg.host} onChange={set("host")} placeholder="e.g. postgres.lan" />
            </Field>
          </div>
          <div className="sm:col-span-2">
            <Field id="pg-port" label="Port" error={errors.port}>
              <Input id="pg-port" {...invalid("pg-port", errors.port)} type="number" value={pg.port} onChange={set("port")} />
            </Field>
          </div>
          <div className="sm:col-span-3">
            <Field id="pg-database" label="Database" error={errors.database}>
              <Input id="pg-database" {...invalid("pg-database", errors.database)} value={pg.database} onChange={set("database")} />
            </Field>
          </div>
          <div className="sm:col-span-3">
            <Field id="pg-schema" label="Schema" hint="Created if it doesn't exist.">
              <Input id="pg-schema" value={pg.schema} onChange={set("schema")} />
            </Field>
          </div>
          <div className="sm:col-span-3">
            <Field id="pg-user" label="User" error={errors.user}>
              <Input id="pg-user" {...invalid("pg-user", errors.user)} value={pg.user} onChange={set("user")} autoComplete="off" />
            </Field>
          </div>
          <div className="sm:col-span-3">
            <Field id="pg-password" label="Password">
              <Input
                id="pg-password"
                type="password"
                value={pg.password}
                onChange={set("password")}
                autoComplete="new-password"
              />
            </Field>
          </div>
          <div className="sm:col-span-6">
            <Field id="pg-sslmode" label="SSL mode">
              <Select
                value={pg.sslMode}
                onValueChange={(v) => {
                  test.reset()
                  setPg({ ...pg, sslMode: v })
                }}
              >
                <SelectTrigger id="pg-sslmode" className="w-full">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  {status.sslModes.map((m) => (
                    <SelectItem key={m} value={m}>
                      {m}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </Field>
          </div>
        </div>
      )}

      {test.isSuccess && (
        <Alert>
          <CheckCircle2 />
          <AlertDescription>Connected to PostgreSQL.</AlertDescription>
        </Alert>
      )}
      <FormError error={test.error ?? save.error} />

      <FormActions>
        {driver === "postgres" && (
          <Button type="button" variant="outline" disabled={!token || test.isPending} onClick={() => test.mutate()}>
            {test.isPending ? "Testing…" : "Test connection"}
          </Button>
        )}
        <Button type="submit" disabled={!token || save.isPending}>
          {save.isPending ? "Setting up…" : "Continue"}
        </Button>
      </FormActions>
    </form>
  )
}

function AdminStep({ token }: { token: string }) {
  const queryClient = useQueryClient()
  const [username, setUsername] = useState("admin")
  const [password, setPassword] = useState("")
  const [repeat, setRepeat] = useState("")
  const mutation = useMutation({
    mutationFn: () => createAdmin(token, username, password),
    onSuccess: () => queryClient.invalidateQueries(),
  })
  const { errors, check, clear } = useFieldErrors({ username: "admin-username", password: "admin-password", repeat: "admin-repeat" })

  return (
    <form
      noValidate
      className="flex flex-col gap-4"
      onSubmit={(e) => {
        e.preventDefault()
        const found = {
          username: missing(username, "Enter a username."),
          password: password.length < 10 && "Use at least 10 characters.",
          repeat: repeat !== password && "The passwords don't match.",
        }
        if (check(found)) mutation.mutate()
      }}
    >
      <Field id="admin-username" label="Username" error={errors.username}>
        <Input
          id="admin-username"
          {...invalid("admin-username", errors.username)}
          value={username}
          onChange={(e) => {
            clear("username")
            setUsername(e.target.value)
          }}
          autoComplete="username"
        />
      </Field>
      <Field id="admin-password" label="Password" error={errors.password} hint="At least 10 characters.">
        <Input
          id="admin-password"
          {...invalid("admin-password", errors.password)}
          type="password"
          value={password}
          onChange={(e) => {
            clear("password")
            setPassword(e.target.value)
          }}
          autoComplete="new-password"
        />
      </Field>
      <Field id="admin-repeat" label="Repeat password" error={errors.repeat}>
        <Input
          id="admin-repeat"
          {...invalid("admin-repeat", errors.repeat)}
          type="password"
          value={repeat}
          onChange={(e) => {
            clear("repeat")
            setRepeat(e.target.value)
          }}
          autoComplete="new-password"
        />
      </Field>
      <FormError error={mutation.error} />
      <FormActions>
        <Button type="submit" disabled={!token || mutation.isPending}>
          {mutation.isPending ? "Creating…" : "Create account and open Flowmon"}
        </Button>
      </FormActions>
    </form>
  )
}
