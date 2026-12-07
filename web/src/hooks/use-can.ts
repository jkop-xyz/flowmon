import { useQuery } from "@tanstack/react-query"

import { fetchSession, type Permission } from "@/lib/auth"

/** Whether the logged-in user holds a permission. False until the session has loaded. */
export function useCan(permission: Permission): boolean {
  const session = useQuery({
    queryKey: ["session"],
    queryFn: ({ signal }) => fetchSession(signal),
    staleTime: 60_000,
  })
  return session.data?.permissions.includes(permission) ?? false
}
