import { useMutation, useQueryClient } from "@tanstack/react-query"

import { logout, type User } from "@/lib/auth"
import { browserStorage, forgetRecents } from "@/lib/search"

/** Ends the session and forgets what the last user saw, so the next one starts clean. */
export function useLogout() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: logout,
    onSuccess: (result) => {
      const user = queryClient.getQueryData<User | null>(["session"])
      if (user) forgetRecents(browserStorage(), user.username)
      if (result.redirect) {
        window.location.assign(result.redirect)
        return
      }
      queryClient.removeQueries({ predicate: (q) => q.queryKey[0] !== "session" && q.queryKey[0] !== "setup" })
      return queryClient.invalidateQueries()
    },
  })
}
