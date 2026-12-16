import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"

import { TokenTable } from "@/components/api-tokens-card"
import { FormError, QueryError, SectionSkeleton } from "@/components/page"
import { useConfirm } from "@/hooks/use-confirm"
import { saved } from "@/lib/query-client"
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from "@/components/ui/sheet"
import { fetchUserTokens, revokeUserToken, type ApiToken } from "@/lib/tokens"
import type { Account } from "@/lib/users"

/** Users → one user's API tokens, for an admin to see and revoke. */
export function UserTokensSheet({ user, onClose }: { user: Account | null; onClose: () => void }) {
  return (
    <Sheet open={user !== null} onOpenChange={(open) => !open && onClose()}>
      <SheetContent className="data-[side=right]:w-full data-[side=right]:sm:max-w-3xl">
        <SheetHeader>
          <SheetTitle>API tokens of {user?.username}</SheetTitle>
          <SheetDescription>
            Revoking a token stops whatever uses it at once. Their tokens never allow more than their role does.
          </SheetDescription>
        </SheetHeader>
        {user && <UserTokens user={user} />}
      </SheetContent>
    </Sheet>
  )
}

function UserTokens({ user }: { user: Account }) {
  const queryClient = useQueryClient()
  const key = ["user-tokens", user.id]
  const query = useQuery({ queryKey: key, queryFn: ({ signal }) => fetchUserTokens(user.id, signal) })
  const confirm = useConfirm()
  const revoke = useMutation({
    mutationFn: (t: ApiToken) => revokeUserToken(user.id, t.id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: key })
      queryClient.invalidateQueries({ queryKey: ["users"] })
    },
    meta: saved<ApiToken>({ success: (t) => `Revoked "${t.name}" of ${user.username}.`, failed: "Couldn't revoke the token" }),
  })
  return (
    <div className="flex flex-col gap-4 overflow-y-auto px-4 pb-4">
      {query.isPending ? (
        <SectionSkeleton rows={2} />
      ) : query.isError ? (
        <QueryError title="Couldn't load the tokens" error={query.error} />
      ) : (
        <TokenTable
          tokens={query.data.tokens}
          now={query.dataUpdatedAt}
          pending={revoke.isPending}
          onRevoke={async (t) => {
            const ok = await confirm({
              title: `Revoke "${t.name}" of ${user.username}?`,
              body: <p>Anything using it stops working at once. A revoked token can't come back: {user.username} makes a new one.</p>,
              confirmLabel: "Revoke token",
              destructive: true,
            })
            if (ok) revoke.mutate(t)
          }}
        />
      )}
      <FormError error={revoke.error} />
    </div>
  )
}
