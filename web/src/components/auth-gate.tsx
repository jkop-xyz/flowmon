import { useQuery } from "@tanstack/react-query"
import { AlertTriangle, WifiOff } from "lucide-react"
import { useState, type ReactNode } from "react"

import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert"
import { isAppStoreDown, isUnreachable } from "@/lib/connection"
import { Skeleton } from "@/components/ui/skeleton"
import { JustSignedInContext } from "@/hooks/use-just-signed-in"
import { sessionQuery, setupStatusQuery } from "@/lib/queries"
import { ChangePasswordPage, LoginPage, SetUpTwoFactorPage, SetupPage } from "@/pages/auth-pages"

/** What a failed first load says. Only the first load: a loaded app is never replaced by one of these. */
function LoadFailed({ error }: { error: unknown }) {
  const unreachable = isUnreachable(error)
  const appStore = isAppStoreDown(error)
  return (
    <div className="flex min-h-svh items-center justify-center p-4">
      <Alert variant="destructive" className="max-w-md" role="alert">
        {unreachable ? <WifiOff /> : <AlertTriangle />}
        <AlertTitle>
          {unreachable ? "Can't reach Flowmon" : appStore ? "The App Store isn't available" : "Flowmon couldn't start the page"}
        </AlertTitle>
        <AlertDescription>
          {unreachable ? (
            <p>
              The browser got no answer from Flowmon. It may be restarting, for an upgrade for example, or the network or a
              proxy in between is down. This page keeps trying and opens by itself when Flowmon answers.
            </p>
          ) : appStore ? (
            <p>
              Flowmon is running and still collecting Flows, but accounts and settings can't be read right now. This page
              keeps trying and opens by itself when the App Store is back.
            </p>
          ) : (
            <p>
              Flowmon answered with an error
              {error instanceof Error ? `: ${error.message}` : ""}. This page keeps trying.
            </p>
          )}
        </AlertDescription>
      </Alert>
    </div>
  )
}

/** Shows first-run setup, then the login page, and the app once logged in. */
export function AuthGate({ children }: { children: ReactNode }) {
  const setup = useQuery(setupStatusQuery())
  const done = setup.data?.step === "done"
  const session = useQuery(sessionQuery(done))

  // Once one of the gate's screens has been shown, the app that follows comes right after a sign-in.
  const [gated, setGated] = useState(false)
  if (setup.isPending || (done && session.isPending)) {
    return (
      <div className="flex min-h-svh items-center justify-center">
        <Skeleton className="h-48 w-full max-w-sm" />
      </div>
    )
  }
  // Pending is handled above, so an error with no data is a first load that failed.
  if (!setup.data) return <LoadFailed error={setup.error} />
  if (done && session.data === undefined) return <LoadFailed error={session.error} />
  const gate = !done || !session.data || session.data.mustChangePassword || session.data.mustSetUpTwoFactor
  if (gate && !gated) setGated(true)
  if (!done) return <SetupPage status={setup.data} />
  if (!session.data) return <LoginPage />
  // Another user may sign in on another tab. The keys start each screen afresh, so no form keeps what it was filled in with.
  if (session.data.mustChangePassword) return <ChangePasswordPage key={session.data.username} username={session.data.username} />
  if (session.data.mustSetUpTwoFactor) return <SetUpTwoFactorPage key={session.data.username} username={session.data.username} />
  return (
    <JustSignedInContext key={session.data.username} value={gated}>
      {children}
    </JustSignedInContext>
  )
}
