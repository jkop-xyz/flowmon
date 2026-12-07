import { useMutation, useQueryClient } from "@tanstack/react-query"

import { logout } from "@/lib/auth"

/** Ends the session and forgets what the last user saw, so the next one starts clean. */
export function useLogout() {
  const queryClient = useQueryClient()
  return useMutation({
    mutationFn: logout,
    onSuccess: (result) => {
      if (result.redirect) {
        window.location.assign(result.redirect)
        return
      }
      queryClient.removeQueries({ predicate: (q) => q.queryKey[0] !== "session" && q.queryKey[0] !== "setup" })
      return queryClient.invalidateQueries()
    },
  })
}
