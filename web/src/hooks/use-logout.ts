import { useMutation, useQueryClient } from "@tanstack/react-query"

import { logout } from "@/lib/auth"
import { sessionQuery } from "@/lib/queries"
import { forgetUserData } from "@/lib/query-client"
import { browserStorage, forgetRecents } from "@/lib/search"

/** Ends the session and forgets what the last user saw, so the next one starts clean. */
export function useLogout() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: logout,
    onSuccess: (result) => {
      const user = queryClient.getQueryData(sessionQuery().queryKey)
      if (user) forgetRecents(browserStorage(), user.username)
      if (result.redirect) {
        window.location.assign(result.redirect)
        return
      }
      forgetUserData(queryClient)
      return queryClient.invalidateQueries()
    },
  })
}
