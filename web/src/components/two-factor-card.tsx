import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { Copy, Download } from "lucide-react"
import { useMemo, useState, type FormEvent } from "react"
import { Link } from "react-router"

import { CollapsibleRow } from "@/components/collapsible-row"
import { Field, FormActions, FormError } from "@/components/page"
import { Status } from "@/components/status"
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { useSession } from "@/hooks/use-can"
import { encodeQr, qrPath } from "@/lib/qr"
import { useSaveMutation } from "@/lib/query-client"
import {
  beginTwoFactor,
  disableTwoFactor,
  enableTwoFactor,
  fetchTwoFactor,
  groupSecret,
  newRecoveryCodes,
  type TwoFactorSetup as Setup,
} from "@/lib/two-factor"

/** The QR code of an otpauth:// address, black on white so every camera reads it in either theme. */
function QrImage({ text }: { text: string }) {
  const code = useMemo(() => qrPath(encodeQr(text)), [text])
  return (
    <svg viewBox={code.viewBox} role="img" aria-label="QR code to scan with your authenticator app" className="size-44 shrink-0 rounded-md">
      <rect width="100%" height="100%" fill="#fff" />
      <path d={code.path} fill="#000" />
    </svg>
  )
}

/** The recovery codes, shown once: to copy or save before leaving. */
function RecoveryCodes({ codes, onDone, label = "I've saved them" }: { codes: string[]; onDone: () => void; label?: string }) {
  const text = codes.join("\n") + "\n"
  const download = () => {
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }))
    const a = document.createElement("a")
    a.href = url
    a.download = "flowmon-recovery-codes.txt"
    a.click()
    URL.revokeObjectURL(url)
  }
  return (
    <div className="flex flex-col gap-4">
      <Alert>
        <AlertTitle>Save your recovery codes</AlertTitle>
        <AlertDescription>
          <p>
            Each code signs you in once if you lose your phone. They aren't shown again, so keep them somewhere other than
            your phone.
          </p>
        </AlertDescription>
      </Alert>
      <ul className="grid grid-cols-2 gap-x-6 gap-y-1 rounded-lg border p-4 font-mono text-sm select-all" aria-label="Recovery codes">
        {codes.map((c) => (
          <li key={c}>{c}</li>
        ))}
      </ul>
      <FormActions>
        <Button type="button" size="sm" variant="outline" onClick={() => void navigator.clipboard?.writeText(text)}>
          <Copy />
          Copy
        </Button>
        <Button type="button" size="sm" variant="outline" onClick={download}>
          <Download />
          Download
        </Button>
        <Button type="button" size="sm" onClick={onDone}>
          {label}
        </Button>
      </FormActions>
    </div>
  )
}

/**
 * Scan the code or type the secret, confirm with a code from the app, then save the recovery codes.
 * The account only changes once the code is right, so a half-finished setup locks nobody out.
 */
export function TwoFactorSetup({ onBegin, onDone, onCancel }: { onBegin?: () => void; onDone: () => void; onCancel?: () => void }) {
  const [setup, setSetup] = useState<Setup | null>(null)
  const [code, setCode] = useState("")
  const [codes, setCodes] = useState<string[] | null>(null)
  const begin = useMutation({
    mutationFn: beginTwoFactor,
    onSuccess: (r) => {
      setSetup(r)
      onBegin?.()
    },
  })
  const enable = useSaveMutation({
    mutationFn: () => enableTwoFactor(code),
    onSuccess: (r) => setCodes(r.recoveryCodes),
  }, { success: "Two-factor sign-in is on.", failed: "Couldn't turn on two-factor sign-in" })

  if (codes) return <RecoveryCodes codes={codes} onDone={onDone} />
  if (!setup) {
    return (
      <div className="flex flex-col gap-4">
        <p className="text-sm text-muted-foreground">
          You need an authenticator app such as Google Authenticator, Aegis or 1Password. Flowmon shows a QR code to scan, and
          asks for a code from the app to make sure it works.
        </p>
        <FormError error={begin.error} />
        <FormActions>
          {onCancel && (
            <Button type="button" size="sm" variant="ghost" onClick={onCancel}>
              Cancel
            </Button>
          )}
          <Button type="button" size="sm" disabled={begin.isPending} onClick={() => begin.mutate()}>
            Start setup
          </Button>
        </FormActions>
      </div>
    )
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    enable.mutate()
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      <div className="flex flex-col items-start gap-4 sm:flex-row">
        <QrImage text={setup.uri} />
        <div className="flex min-w-0 flex-col gap-3 text-sm">
          <p>1. Scan the QR code with your authenticator app.</p>
          <div>
            <p className="text-muted-foreground">Or add it by typing this secret (time-based, 6 digits):</p>
            <code className="mt-1 block font-mono text-base break-all text-foreground select-all" aria-label="Secret">
              {groupSecret(setup.secret)
                .split(" ")
                .map((g) => (
                  <span key={g} className="whitespace-nowrap">
                    {g}{" "}
                  </span>
                ))}
            </code>
          </div>
          <p>2. Enter the 6-digit code the app shows.</p>
        </div>
      </div>
      <Field id="two-factor-code" label="Code from the app">
        <Input
          id="two-factor-code"
          inputMode="numeric"
          autoComplete="one-time-code"
          maxLength={7}
          className="max-w-40 font-mono tracking-widest"
          value={code}
          onChange={(e) => {
            enable.reset()
            setCode(e.target.value)
          }}
          autoFocus
        />
      </Field>
      <FormError error={enable.error} />
      <FormActions>
        {onCancel && (
          <Button type="button" size="sm" variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        )}
        <Button type="submit" size="sm" disabled={enable.isPending || code.replace(/\s/g, "").length !== 6}>
          Turn on
        </Button>
      </FormActions>
    </form>
  )
}

type Panel = "disable" | "codes" | "setup" | null

/**
 * Profile → Two-factor sign-in, as a row: On or Off, and Set up from the closed row. Open by itself
 * for a user who must set it up. Hidden for accounts without a password.
 */
export function TwoFactorRow() {
  const queryClient = useQueryClient()
  const query = useQuery({ queryKey: ["two-factor"], queryFn: ({ signal }) => fetchTwoFactor(signal) })
  const mustSetUp = useSession()?.mustSetUpTwoFactor ?? false
  const [panel, setPanel] = useState<Panel>(null)
  const status = query.data
  if (!status?.password) return null
  const refresh = () => {
    setPanel(null)
    void queryClient.invalidateQueries({ queryKey: ["two-factor"] })
    void queryClient.invalidateQueries({ queryKey: ["session"] })
  }
  const low = status.enabled && status.recoveryCodesLeft <= 3

  return (
    <CollapsibleRow
      id="two-factor"
      heading="h2"
      title="Two-factor sign-in"
      summary={
        <Status
          tone={low ? "warning" : status.enabled ? "ok" : "idle"}
          label={status.enabled ? "On" : "Off"}
          detail={low ? `${status.recoveryCodesLeft} recovery codes left` : undefined}
        />
      }
      action={
        // A link to the row's own anchor opens it, also after it was closed by hand.
        status.available &&
        !status.enabled && (
          <Button asChild size="sm" variant="outline">
            <Link to={{ hash: "two-factor" }} replace>
              Set up
            </Link>
          </Button>
        )
      }
      attention={mustSetUp && !status.enabled}
    >
      <p className="text-sm text-muted-foreground">
        {status.enabled
          ? "Signing in with your password also asks for a code from your authenticator app."
          : "Ask for a code from an authenticator app as well as your password."}
      </p>
      {!status.available && (
        <p className="text-sm text-muted-foreground">
          Two-factor sign-in isn't available: Flowmon has no key to seal the secret with.
        </p>
      )}
      {status.enabled && panel === null && (
        <>
          <p className="text-sm text-muted-foreground">
            <span className={low ? "font-medium text-destructive" : undefined}>
              {status.recoveryCodesLeft} of 10 recovery codes left.
            </span>{" "}
            {low && "Make new ones before you run out. "}
            {status.required && "An admin requires two-factor sign-in for your account, so it can't be turned off."}
          </p>
          {status.available && (
            <FormActions>
              <Button size="sm" variant="outline" onClick={() => setPanel("codes")}>
                New recovery codes
              </Button>
              {!status.required && (
                <Button size="sm" variant="outline" onClick={() => setPanel("disable")}>
                  Turn off
                </Button>
              )}
            </FormActions>
          )}
        </>
      )}
      {/* Once begun it stays mounted: a refetch that says "on" must not take the one-time recovery codes away. */}
      {((!status.enabled && status.available) || panel === "setup") && (
        <TwoFactorSetup onBegin={() => setPanel("setup")} onDone={refresh} />
      )}
      {panel === "disable" && <ConfirmForm kind="disable" onDone={refresh} onCancel={() => setPanel(null)} />}
      {panel === "codes" && <ConfirmForm kind="codes" onDone={refresh} onCancel={() => setPanel(null)} />}
    </CollapsibleRow>
  )
}

/** Turning it off, or making new recovery codes, needs a code (and for turning off, the password): it changes how the account is protected. */
function ConfirmForm({ kind, onDone, onCancel }: { kind: "disable" | "codes"; onDone: () => void; onCancel: () => void }) {
  const [password, setPassword] = useState("")
  const [code, setCode] = useState("")
  const [codes, setCodes] = useState<string[] | null>(null)
  const run = useSaveMutation({
    mutationFn: async () => (kind === "disable" ? (await disableTwoFactor(password, code), null) : (await newRecoveryCodes(code)).recoveryCodes),
    onSuccess: (list) => (list ? setCodes(list) : onDone()),
  }, {
    success: kind === "disable" ? "Two-factor sign-in is off." : "New recovery codes made. The old ones no longer work.",
    failed: kind === "disable" ? "Couldn't turn off two-factor sign-in" : "Couldn't make new recovery codes",
  })
  if (codes) return <RecoveryCodes codes={codes} onDone={onDone} />
  const submit = (e: FormEvent) => {
    e.preventDefault()
    run.mutate()
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-4">
      {kind === "disable" && (
        <Field id="two-factor-password" label="Password">
          <Input
            id="two-factor-password"
            type="password"
            autoComplete="current-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
        </Field>
      )}
      <Field id="two-factor-confirm-code" label="Code from the app, or a recovery code">
        <Input
          id="two-factor-confirm-code"
          autoComplete="one-time-code"
          className="max-w-56 font-mono"
          value={code}
          onChange={(e) => setCode(e.target.value)}
        />
      </Field>
      {kind === "codes" && <p className="text-xs text-muted-foreground">The old recovery codes stop working.</p>}
      <FormError error={run.error} />
      <FormActions>
        <Button type="button" size="sm" variant="ghost" onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" size="sm" disabled={run.isPending}>
          {kind === "disable" ? "Turn off two-factor sign-in" : "Make new codes"}
        </Button>
      </FormActions>
    </form>
  )
}
