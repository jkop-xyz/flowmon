import { useQuery, useQueryClient } from "@tanstack/react-query"
import { useSearchParams } from "react-router"

import { CollapsibleRow } from "@/components/collapsible-row"
import { FormActions, FormError } from "@/components/page"
import { Status } from "@/components/status"
import { Button } from "@/components/ui/button"
import { ssoErrorMessage, startLink, unlinkSSO } from "@/lib/sso"
import { useSaveMutation } from "@/lib/query-client"
import { mySSOQuery, roots } from "@/lib/queries"

/** Profile → Single sign-on, as a row: link this account to the identity provider, or unlink it. Hidden while SSO is off. */
export function SSORow() {
  const queryClient = useQueryClient()
  const [params] = useSearchParams()
  const query = useQuery(mySSOQuery())
  const link = useSaveMutation({
    mutationFn: startLink,
    // The provider asks you to sign in there, then sends you back to this page.
    onSuccess: ({ url }) => window.location.assign(url),
  }, { success: null, failed: "Couldn't link your SSO account", show: "single-sign-on" })
  const unlink = useSaveMutation({
    mutationFn: unlinkSSO,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: roots.mySSO }),
  }, { success: "Single sign-on unlinked.", failed: "Couldn't unlink single sign-on" })
  const sso = query.data
  if (!sso?.enabled) return null
  const linkError = ssoErrorMessage(params.get("sso_error"))

  return (
    <CollapsibleRow
      id="single-sign-on"
      heading="h2"
      title="Single sign-on"
      summary={<Status tone={sso.linked ? "ok" : "idle"} label={sso.linked ? "Linked" : "Not linked"} />}
      action={
        !sso.linked && (
          <Button size="sm" variant="outline" disabled={link.isPending} onClick={() => link.mutate()}>
            Link your SSO account
          </Button>
        )
      }
      attention={(!!linkError || !!link.error) && !sso.linked}
    >
      <p className="text-sm text-muted-foreground">
        {sso.linked
          ? "You can sign in with your identity provider as well as your password."
          : "Link your identity provider account to sign in with it instead of a password."}
      </p>
      {sso.linked &&
        (sso.hasPassword ? (
          <FormActions>
            <Button size="sm" variant="outline" disabled={unlink.isPending} onClick={() => unlink.mutate()}>
              Unlink
            </Button>
          </FormActions>
        ) : (
          <p className="text-sm text-muted-foreground">
            This account has no password, so single sign-on is the only way in and can't be unlinked.
          </p>
        ))}
      <FormError error={link.error ?? unlink.error ?? (sso.linked ? undefined : linkError)} />
    </CollapsibleRow>
  )
}
