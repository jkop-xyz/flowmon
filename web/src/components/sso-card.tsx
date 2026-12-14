import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { useSearchParams } from "react-router"

import { FormError } from "@/components/page"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardAction, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { fetchMySSO, ssoErrorMessage, startLink, unlinkSSO } from "@/lib/sso"

/** Profile → Single sign-on: link this account to the identity provider, or unlink it. Hidden while SSO is off. */
export function SSOCard() {
  const queryClient = useQueryClient()
  const [params] = useSearchParams()
  const query = useQuery({ queryKey: ["my-sso"], queryFn: ({ signal }) => fetchMySSO(signal) })
  const link = useMutation({
    mutationFn: startLink,
    // The provider asks you to sign in there, then sends you back to this page.
    onSuccess: ({ url }) => window.location.assign(url),
  })
  const unlink = useMutation({
    mutationFn: unlinkSSO,
    onSuccess: () => queryClient.invalidateQueries({ queryKey: ["my-sso"] }),
  })
  const sso = query.data
  if (!sso?.enabled) return null
  const linkError = ssoErrorMessage(params.get("sso_error"))

  return (
    <Card>
      <CardHeader>
        <CardTitle className="flex items-center gap-2">
          Single sign-on
          {sso.linked && <Badge variant="secondary">Linked</Badge>}
        </CardTitle>
        <CardDescription>
          {sso.linked
            ? "You can sign in with your identity provider as well as your password."
            : "Link your identity provider account to sign in with it instead of a password."}
        </CardDescription>
        <CardAction>
          {sso.linked ? (
            <Button
              size="sm"
              variant="outline"
              disabled={unlink.isPending || !sso.hasPassword}
              onClick={() => unlink.mutate()}
            >
              Unlink
            </Button>
          ) : (
            <Button size="sm" variant="outline" disabled={link.isPending} onClick={() => link.mutate()}>
              Link your SSO account
            </Button>
          )}
        </CardAction>
      </CardHeader>
      <CardContent className="flex flex-col gap-2">
        {sso.linked && !sso.hasPassword && (
          <p className="text-sm text-muted-foreground">
            This account has no password, so single sign-on is the only way in and can't be unlinked.
          </p>
        )}
        {linkError && !sso.linked && <p className="text-sm text-destructive">{linkError}</p>}
        <FormError error={link.error ?? unlink.error} />
      </CardContent>
    </Card>
  )
}
